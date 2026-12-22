package api

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/pkg/auth"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestConfigCorrectnessFixedScoreBounds(t *testing.T) {
	for _, points := range []string{"50", "200", "0"} {
		updates, _, _, err := parseChallengeUpdate(challengeUpdateContext(url.Values{"points": {points}}), database.Challenge{Points: 100, MinPoints: 100, MaxPoints: 100})
		if err != nil {
			t.Fatal(err)
		}
		if updates["points"] != updates["min_points"] || updates["points"] != updates["max_points"] {
			t.Fatalf("fixed bounds did not follow points: %v", updates)
		}
	}
	for _, points := range []string{"49", "201"} {
		if _, _, _, err := parseChallengeUpdate(challengeUpdateContext(url.Values{"points": {points}}), database.Challenge{MinPoints: 50, MaxPoints: 200}); err == nil {
			t.Fatalf("accepted out-of-range dynamic points %s", points)
		}
	}
}

func TestConfigCorrectnessEffectiveExpirationFromStage(t *testing.T) {
	oldDir, oldCfg := core.BEAST_GLOBAL_DIR, config.Cfg
	core.BEAST_GLOBAL_DIR = t.TempDir()
	config.Cfg = &config.BeastConfig{InstanceConfig: config.InstanceConfig{DefaultExpiration: 900}}
	t.Cleanup(func() { core.BEAST_GLOBAL_DIR, config.Cfg = oldDir, oldCfg })
	challenge := database.Challenge{Name: "lifetime", Instanced: true, InstanceExpiration: 900, Status: core.DEPLOY_STATUS["deployed"]}
	stage := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, challenge.Name)
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(stage, core.CHALLENGE_CONFIG_FILE_NAME)
	for _, explicit := range []int64{0, 1200} {
		if err := os.WriteFile(path, []byte(fmt.Sprintf("[challenge.metadata]\ninstance_expiration = %d\n", explicit)), 0600); err != nil {
			t.Fatal(err)
		}
		for _, global := range []int64{900, 600} {
			config.Cfg.InstanceConfig.DefaultExpiration = global
			metadata, err := challengeMetadata(challenge, 0, false)
			if err != nil {
				t.Fatal(err)
			}
			// This is the same staged read/resolution used by SpawnInstance.
			staged, err := config.LoadChallengeConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			if metadata.InstanceExpiration != staged.Challenge.Metadata.GetInstanceExpiration() {
				t.Fatalf("API/spawn expiration mismatch: %+v", metadata)
			}
			want := explicit
			if want == 0 {
				want = global
			}
			if metadata.InstanceExpiration != want {
				t.Fatalf("expiration = %d, want %d", metadata.InstanceExpiration, want)
			}
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := challengeMetadata(challenge, 0, false); err == nil {
		t.Fatal("missing stage must not advertise stale lifetime")
	}
}

func TestMetadataCollectionIsolatesUnavailableStage(t *testing.T) {
	oldDir, oldCfg := core.BEAST_GLOBAL_DIR, config.Cfg
	core.BEAST_GLOBAL_DIR = t.TempDir()
	config.Cfg = &config.BeastConfig{InstanceConfig: config.InstanceConfig{DefaultExpiration: 600}}
	t.Cleanup(func() { core.BEAST_GLOBAL_DIR, config.Cfg = oldDir, oldCfg })
	stage := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, "healthy")
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, core.CHALLENGE_CONFIG_FILE_NAME), []byte("[challenge.metadata]\ninstance_expiration = 1200\n"), 0600); err != nil {
		t.Fatal(err)
	}
	brokenStage := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, "broken")
	if err := os.MkdirAll(brokenStage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brokenStage, core.CHALLENGE_CONFIG_FILE_NAME), []byte("[invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	challenges := []database.Challenge{
		{Name: "missing", Instanced: true, InstanceExpiration: 900, Status: core.DEPLOY_STATUS["deployed"]},
		{Name: "broken", Instanced: true, InstanceExpiration: 900, Status: core.DEPLOY_STATUS["deployed"]},
		{Name: "healthy", Instanced: true, InstanceExpiration: 900, Status: core.DEPLOY_STATUS["deployed"]},
		{Name: "shared", Status: core.DEPLOY_STATUS["deployed"]},
	}
	for _, role := range []string{"contestant", "admin"} {
		got, err := collectChallengeMetadata(database.User{AuthModel: auth.AuthModel{Role: core.USER_ROLES[role]}}, challenges, func(uint, uint) (uint16, bool, error) {
			return 3, true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].Name != "healthy" || got[0].InstanceExpiration != 1200 || got[1].Name != "shared" || got[0].SolvesNumber != 3 || !got[0].SolveStatus {
			t.Fatalf("%s collection returned stale/unavailable metadata: %+v", role, got)
		}
	}
}

func TestConfigCorrectnessFixedScoreDatabaseEdit(t *testing.T) {
	dsn := os.Getenv("BEAST_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("set BEAST_TEST_PG_DSN to run API configuration PostgreSQL test")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	schema := fmt.Sprintf("beast_api_config_%d", time.Now().UnixNano())
	if err := db.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Exec("DROP SCHEMA " + schema + " CASCADE").Error; _ = sqlDB.Close() })
	if err := db.Exec("SET search_path TO " + schema).Error; err != nil {
		t.Fatal(err)
	}
	oldDB, oldMux := database.Db, database.DBMux
	database.Db, database.DBMux = db, &sync.RWMutex{}
	t.Cleanup(func() { database.Db, database.DBMux = oldDB, oldMux })
	if err := db.AutoMigrate(&database.User{}, &database.Challenge{}, &database.Tag{}, &database.Port{}); err != nil {
		t.Fatal(err)
	}
	author := database.User{AuthModel: auth.AuthModel{Username: "author", Role: core.USER_ROLES["author"]}}
	if err := db.Create(&author).Error; err != nil {
		t.Fatal(err)
	}
	challenge := database.Challenge{Name: "fixed", AuthorID: author.ID, Format: "static", Points: 100, MinPoints: 100, MaxPoints: 100}
	if err := db.Create(&challenge).Error; err != nil {
		t.Fatal(err)
	}
	for _, points := range []string{"200", "50"} {
		c := challengeUpdateContext(url.Values{"name": {"fixed"}, "points": {points}, "flag": {"new-flag"}, "desc": {"new description"}})
		updateChallengeInfoHandler(c)
		if c.Writer.Status() != http.StatusOK {
			t.Fatalf("edit failed: %d", c.Writer.Status())
		}
		if err := db.First(&challenge, challenge.ID).Error; err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(challenge.Points) != points || challenge.MinPoints != challenge.Points || challenge.MaxPoints != challenge.Points || challenge.Flag != "new-flag" || challenge.Description != "new description" {
			t.Fatalf("edit not persisted: %+v", challenge)
		}
	}
}
