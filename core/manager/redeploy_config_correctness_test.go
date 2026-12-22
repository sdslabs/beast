package manager

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/pkg/auth"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func setupRedeployConfigCorrectnessDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("BEAST_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("set BEAST_TEST_PG_DSN to run manager configuration PostgreSQL tests")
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
	schema := fmt.Sprintf("beast_manager_config_%d", time.Now().UnixNano())
	if err := db.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.Exec("DROP SCHEMA " + schema + " CASCADE").Error
		_ = sqlDB.Close()
	})
	if err := db.Exec("SET search_path TO " + schema).Error; err != nil {
		t.Fatal(err)
	}
	oldDB, oldMux := database.Db, database.DBMux
	database.Db, database.DBMux = db, &sync.RWMutex{}
	t.Cleanup(func() { database.Db, database.DBMux = oldDB, oldMux })
	if err := db.AutoMigrate(&database.User{}, &database.Challenge{}, &database.Tag{}, &database.Port{}, &database.Hint{}, &database.UserHint{}, &database.UserChallenges{}, &database.ChallengeAttempt{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func redeployConfigCorrectnessFixture() config.BeastChallengeConfig {
	var c config.BeastChallengeConfig
	c.Author = config.Author{Name: "author", Email: "author@example.test"}
	c.Challenge.Metadata = config.ChallengeMetadata{Name: "redeploy-config", Type: core.STATIC_CHALLENGE_TYPE_NAME, Flag: "old-flag", Description: "old description", Points: 100, Tags: []string{"old"}}
	c.Challenge.Metadata.Hints = append(c.Challenge.Metadata.Hints, struct {
		Text   string `toml:"text"`
		Points uint   `toml:"points"`
	}{"purchased", 10})
	return c
}

func TestRedeployConfigCorrectnessPreservesHistory(t *testing.T) {
	db := setupRedeployConfigCorrectnessDB(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	c := redeployConfigCorrectnessFixture()
	author := database.User{Name: c.Author.Name, Email: c.Author.Email, AuthModel: auth.AuthModel{Username: "author", Role: core.USER_ROLES["author"]}}
	check(db.Create(&author).Error)
	var challenge database.Challenge
	check(UpdateOrCreateChallengeDbEntry(&challenge, c, ""))
	id, created := challenge.ID, challenge.CreatedAt
	player := database.User{Email: "player@example.test", AuthModel: auth.AuthModel{Username: "player", Role: core.USER_ROLES["contestant"]}, Score: 90}
	check(db.Create(&player).Error)
	var hint database.Hint
	check(db.Where("challenge_id = ?", id).First(&hint).Error)
	check(db.Create(&database.UserHint{UserID: player.ID, ChallengeID: id, HintID: hint.HintID}).Error)
	check(db.Create(&database.UserChallenges{UserID: player.ID, ChallengeID: id, Tries: 3, Solved: true}).Error)
	check(db.Create(&database.ChallengeAttempt{UserId: player.ID, ChallengeID: id, Correct: true, Flag: "old-flag"}).Error)
	check(db.Model(&challenge).Update("points", 75).Error)
	maintainer := database.User{Email: "manager@example.test", AuthModel: auth.AuthModel{Username: "manager", Role: core.USER_ROLES["maintainer"]}}
	check(db.Create(&maintainer).Error)
	c.Maintainers = []config.Author{{Email: maintainer.Email}}
	newAuthor := database.User{Name: "new author", Email: "new-author@example.test", AuthModel: auth.AuthModel{Username: "new-author", Role: core.USER_ROLES["author"]}}
	check(db.Create(&newAuthor).Error)
	c.Author = config.Author{Name: newAuthor.Name, Email: newAuthor.Email}
	c.Challenge.Metadata.Flag, c.Challenge.Metadata.Description = "new-flag", "new description"
	c.Challenge.Metadata.Tags = []string{"new"}
	c.Challenge.Metadata.PreReqs = []string{"intro"}
	c.Challenge.Metadata.Points = 500 // redeploy must not rescore existing play
	check(UpdateOrCreateChallengeDbEntry(&challenge, c, ""))
	if challenge.ID != id || challenge.AuthorID != newAuthor.ID || !challenge.CreatedAt.Equal(created) || challenge.Flag != "new-flag" || challenge.Description != "new description" || challenge.PreReqs != "intro" || challenge.Points != 75 || challenge.MinPoints != 100 || challenge.MaxPoints != 100 {
		t.Fatalf("unexpected refreshed challenge: %+v", challenge)
	}
	if len(challenge.Tags) != 1 || challenge.Tags[0].TagName != "new" || len(challenge.Users) != 2 {
		t.Fatalf("relations not refreshed: %+v", challenge)
	}
	var play database.UserChallenges
	check(db.Where("user_id = ? AND challenge_id = ?", player.ID, id).First(&play).Error)
	if !play.Solved || play.Tries != 3 {
		t.Fatalf("lost play history: %+v", play)
	}
	var count int64
	check(db.Model(&database.ChallengeAttempt{}).Where("challenge_id = ?", id).Count(&count).Error)
	if count != 1 {
		t.Fatal("lost attempt history")
	}
	check(db.Model(&database.UserHint{}).Where("hint_id = ?", hint.HintID).Count(&count).Error)
	if count != 1 {
		t.Fatal("lost hint purchase")
	}
	check(db.First(&player, player.ID).Error)
	if player.Score != 90 {
		t.Fatal("redeploy changed player points")
	}
	// A changed purchased hint rejects ALL metadata/relation changes.
	c.Challenge.Metadata.Flag = "must-not-persist"
	c.Challenge.Metadata.Hints[0].Text = "replacement"
	if err := UpdateOrCreateChallengeDbEntry(&challenge, c, ""); err == nil {
		t.Fatal("edited purchased hint accepted")
	}
	check(db.First(&challenge, id).Error)
	if challenge.Flag != "new-flag" {
		t.Fatal("failed refresh was not atomic")
	}
}

func TestRedeployConfigCorrectnessMissingAuthor(t *testing.T) {
	db := setupRedeployConfigCorrectnessDB(t)
	c := redeployConfigCorrectnessFixture()
	var challenge database.Challenge
	if err := UpdateOrCreateChallengeDbEntry(&challenge, c, ""); err == nil {
		t.Fatal("created missing author without password")
	}
	oldIter, oldLength := auth.ITERATIONS, auth.HASH_LENGTH
	auth.ITERATIONS, auth.HASH_LENGTH = 1, 32
	t.Cleanup(func() { auth.ITERATIONS, auth.HASH_LENGTH = oldIter, oldLength })
	if err := UpdateOrCreateChallengeDbEntry(&challenge, c, "test-password"); err != nil {
		t.Fatal(err)
	}
	var author database.User
	if err := db.First(&author, challenge.AuthorID).Error; err != nil {
		t.Fatal(err)
	}
	if author.Email != c.Author.Email || author.Role != core.USER_ROLES["author"] || len(author.Password) == 0 {
		t.Fatalf("bad created author: %+v", author)
	}
	// Unpurchased hints may be replaced without accumulating obsolete hints.
	c.Challenge.Metadata.Hints[0].Text = "updated unpurchased hint"
	if err := UpdateOrCreateChallengeDbEntry(&challenge, c, ""); err != nil {
		t.Fatal(err)
	}
	var hints []database.Hint
	if err := db.Where("challenge_id = ?", challenge.ID).Find(&hints).Error; err != nil {
		t.Fatal(err)
	}
	if len(hints) != 1 || hints[0].Description != "updated unpurchased hint" {
		t.Fatalf("unpaid hint not synchronized: %+v", hints)
	}
	// A real author-query failure must not fall through to account creation.
	if err := db.Exec("ALTER TABLE users RENAME COLUMN email TO unavailable_email").Error; err != nil {
		t.Fatal(err)
	}
	c.Challenge.Metadata.Name = "another-challenge"
	var missing database.Challenge
	err := UpdateOrCreateChallengeDbEntry(&missing, c, "test-password")
	var pgError *pgconn.PgError
	if !errors.As(err, &pgError) || pgError.Code != "42703" {
		t.Fatalf("author query failure was not preserved: %v", err)
	}
}
