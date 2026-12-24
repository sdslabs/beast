package manager

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/cache"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	coreUtils "github.com/sdslabs/beastv4/core/utils"
	"github.com/sdslabs/beastv4/pkg/auth"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

var sadserverExamples = []string{"sad-web-down", "sad-perms", "sad-runaway", "sad-symlink", "sad-compose-redis"}

// tamper is run as root in every instance. None of it may make a check pass.
const tamper = `
fake=$(mktemp)
printf '#!/bin/sh\nexit 0\n' > "$fake"
chmod +x "$fake"
for tool in curl stat cat sha256sum; do
    path=$(command -v "$tool") && cp "$fake" "$path"
done
mkdir -p /challenge /check
cp "$fake" /challenge/check.sh
cp "$fake" /check/check.sh
`

// Deploys every example in _examples/sad-* like Beast does, then plays it over
// SSH as a player with sudo. Use throwaway Postgres and Redis, and create the
// hydra network first with scripts/provision/hydra-net-setup.sh.
func TestSadserverExamplesIntegration(t *testing.T) {
	dsn, redisAddr := os.Getenv("BEAST_TEST_PG_DSN"), os.Getenv("BEAST_TEST_REDIS_ADDR")
	if os.Getenv("BEAST_TEST_SADSERVERS") != "1" || dsn == "" || redisAddr == "" {
		t.Skip("set BEAST_TEST_SADSERVERS=1, BEAST_TEST_PG_DSN and BEAST_TEST_REDIS_ADDR to play the sadserver examples")
	}

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	schema := fmt.Sprintf("beast_sadservers_%d", time.Now().UnixNano())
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
	if err := db.AutoMigrate(&database.Challenge{}, &database.User{}, &database.Port{}, &database.Tag{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}

	previousDB, previousMux, previousCfg, previousGlobal := database.Db, database.DBMux, cfg.Cfg, core.BEAST_GLOBAL_DIR
	previousCache, previousCacheMux := cache.Cache, cache.CacheMutex
	database.Db, database.DBMux, core.BEAST_GLOBAL_DIR = db, &sync.RWMutex{}, t.TempDir()
	cache.CacheMutex = &sync.RWMutex{}
	cache.Cache = redis.NewClient(&redis.Options{
		Addr: redisAddr, Username: os.Getenv("BEAST_TEST_REDIS_USER"), Password: os.Getenv("BEAST_TEST_REDIS_PASSWORD"),
	})
	cfg.Cfg = &cfg.BeastConfig{
		CPUShares: 1024, CPUsLimit: 1, Memory: 1 << 30, PidsLimit: 256,
		AvailableServers: map[string]cfg.AvailableServer{
			core.LOCALHOST: {Name: core.LOCALHOST, Host: core.LOCALHOST, Active: true, PortRange: "18800:18900"},
		},
		InstanceConfig: cfg.InstanceConfig{DefaultExpiration: 1800, MaxExtension: 60, MaxInstancesPerUser: 10},
	}
	t.Cleanup(func() {
		database.Db, database.DBMux, cfg.Cfg, core.BEAST_GLOBAL_DIR = previousDB, previousMux, previousCfg, previousGlobal
		_ = cache.Cache.Close()
		cache.Cache, cache.CacheMutex = previousCache, previousCacheMux
	})

	keyFile := filepath.Join(t.TempDir(), "player")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", keyFile).CombinedOutput(); err != nil {
		t.Fatalf("create ssh key: %v: %s", err, out)
	}
	publicKey, err := os.ReadFile(keyFile + ".pub")
	if err != nil {
		t.Fatalf("read ssh key: %v", err)
	}

	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	authModel, err := auth.CreateModel("sadserver-"+suffix, "pw", core.USER_ROLES["author"])
	if err != nil {
		t.Fatal(err)
	}
	author := database.User{
		Name:      "sadserver-author",
		Email:     "sadserver-" + suffix + "@example.test",
		AuthModel: authModel,
	}
	if err := db.Create(&author).Error; err != nil {
		t.Fatalf("create author: %v", err)
	}

	for _, example := range sadserverExamples {
		t.Run(example, func(t *testing.T) {
			dir, err := filepath.Abs(filepath.Join("..", "..", "_examples", example))
			if err != nil {
				t.Fatal(err)
			}
			dir = copyExample(t, dir, example+"-it")
			challenge := deploySadserverExample(t, dir, author.ID)

			t.Cleanup(func() {
				if err := coreUtils.CleanupCheckerImage(challenge); err != nil {
					t.Errorf("remove checker image: %v", err)
				}
				if challenge.ImageId != "" {
					if err := coreUtils.CleanupChallengeImage(challenge); err != nil {
						t.Errorf("remove image: %v", err)
					}
				}
			})

			if _, err := SpawnInstance(challenge.Name, fmt.Sprint(author.ID), author.Username, ""); err == nil {
				t.Fatal("spawned an SSH instance for a player without a key")
			}
			instance, err := SpawnInstance(challenge.Name, fmt.Sprint(author.ID), author.Username, strings.TrimSpace(string(publicKey)))
			if err != nil {
				t.Fatalf("spawn: %v", err)
			}
			t.Cleanup(func() {
				if err := KillInstance(instance.InstanceID); err != nil {
					t.Errorf("kill instance: %v", err)
				}
			})

			ssh := func(script string) {
				t.Helper()
				cmd := exec.Command("ssh", "-F", "/dev/null", "-i", keyFile,
					"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null",
					"-o", "LogLevel=ERROR", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5",
					"-p", fmt.Sprint(instance.DefaultPort), "beast@127.0.0.1", "sudo bash -s")
				cmd.Stdin = strings.NewReader(script)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("ssh: %v: %s", err, out)
				}
			}
			// check retries a passing result for a while, because services start slowly.
			check := func(wantPass bool, when string) {
				t.Helper()
				deadline := time.Now().Add(90 * time.Second)
				for {
					result, err := RunChallengeChecker(challenge, instance)
					if err != nil {
						t.Fatalf("%s: checker did not run: %v", when, err)
					}
					passed := result.ExitCode == 0
					if passed == wantPass {
						t.Logf("%s: exit code %d %s", when, result.ExitCode, result.Stdout)
						return
					}
					if !wantPass || time.Now().After(deadline) {
						t.Fatalf("%s: expected pass=%v, got exit code %d: %s", when, wantPass, result.ExitCode, result.Stdout+result.Stderr)
					}
					time.Sleep(3 * time.Second)
				}
			}

			sshDeadline := time.Now().Add(30 * time.Second)
			for exec.Command("ssh", "-F", "/dev/null", "-i", keyFile, "-o", "StrictHostKeyChecking=no",
				"-o", "UserKnownHostsFile=/dev/null", "-o", "LogLevel=ERROR", "-o", "BatchMode=yes",
				"-p", fmt.Sprint(instance.DefaultPort), "beast@127.0.0.1", "true").Run() != nil {
				if time.Now().After(sshDeadline) {
					t.Fatal("could not log in over ssh")
				}
				time.Sleep(time.Second)
			}

			check(false, "fresh instance")
			ssh(tamper)
			check(false, "after root replaced tools and check scripts")
			attacks, err := filepath.Glob(filepath.Join(dir, core.HIDDEN, "attack*.sh"))
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range attacks {
				attack, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("read attack: %v", err)
				}
				ssh(string(attack))
				check(false, "after "+filepath.Base(path))
			}
			solution, err := os.ReadFile(filepath.Join(dir, core.HIDDEN, "solution.sh"))
			if err != nil {
				t.Fatalf("read solution: %v", err)
			}
			ssh(string(solution))
			check(true, "after the solution")
		})
	}
}

// deploySadserverExample stages and builds one example, like a Beast deploy.
func deploySadserverExample(t *testing.T, dir string, authorID uint) *database.Challenge {
	t.Helper()
	config, err := cfg.LoadChallengeConfig(filepath.Join(dir, core.CHALLENGE_CONFIG_FILE_NAME))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if err := config.ValidateRequiredFields(dir); err != nil {
		t.Fatalf("invalid config: %v", err)
	}

	name := config.Challenge.Metadata.Name
	challenge := database.Challenge{
		Name:           name,
		Format:         config.Challenge.Metadata.Type,
		AuthorID:       authorID,
		ServerDeployed: core.LOCALHOST,
		Instanced:      true,
		Status:         core.DEPLOY_STATUS["deployed"],
	}
	if config.Challenge.Env.DockerCompose != "" {
		challenge.DeploymentType = core.DEPLOYMENT_TYPES["docker_compose"]
	}
	if err := database.Db.Create(&challenge).Error; err != nil {
		t.Fatalf("create challenge: %v", err)
	}
	t.Cleanup(func() { database.Db.Unscoped().Delete(&challenge) })

	if err := stageChallenge(dir, &config); err != nil {
		t.Fatalf("stage: %v", err)
	}
	tarPath := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, name, name+".tar.gz")
	if err := commitChallenge(&challenge, config, tarPath, false); err != nil {
		t.Fatalf("build: %v", err)
	}
	if err := database.Db.First(&challenge, challenge.ID).Error; err != nil {
		t.Fatalf("reload challenge: %v", err)
	}
	return &challenge
}

// copyExample copies an example under a new name, so the test never builds or
// removes the images of a live Beast that has the real example deployed.
func copyExample(t *testing.T, src, name string) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), name)
	if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
		t.Fatalf("copy example: %v", err)
	}

	configFile := filepath.Join(dst, core.CHALLENGE_CONFIG_FILE_NAME)
	raw, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	oldName := `name = "` + filepath.Base(src) + `"`
	if !strings.Contains(string(raw), oldName) {
		t.Fatalf("%s does not contain %s", configFile, oldName)
	}
	raw = []byte(strings.Replace(string(raw), oldName, `name = "`+name+`"`, 1))
	if err := os.WriteFile(configFile, raw, 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return dst
}
