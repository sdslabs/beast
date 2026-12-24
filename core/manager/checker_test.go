package manager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/utils"
)

func checkerFixture(t *testing.T, name string) (string, string, *cfg.BeastChallengeConfig) {
	t.Helper()
	previous := core.BEAST_GLOBAL_DIR
	core.BEAST_GLOBAL_DIR = t.TempDir()
	t.Cleanup(func() { core.BEAST_GLOBAL_DIR = previous })

	dir := filepath.Join(t.TempDir(), name)
	for file, content := range map[string]string{
		"beast.toml":          "[challenge.checker]\n",
		"Dockerfile":          "FROM scratch\nCOPY . .\n",
		"readme.txt":          "public",
		"app/checker/run.sh":  "not the checker",
		"checker/Dockerfile":  "FROM scratch\n",
		"checker/check.sh":    "secret-check",
		"checker/lib/data.sh": "secret-data",
	} {
		path := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var config cfg.BeastChallengeConfig
	config.Challenge.Metadata.Name = name
	config.Challenge.Metadata.Type = core.BARE_CHALLENGE_TYPE_NAME
	config.Challenge.Metadata.Instanced = true
	config.Challenge.Checker = &cfg.ChallengeChecker{}
	return dir, filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, name), &config
}

func extractArchive(t *testing.T, archive string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "extracted")
	if err := utils.ExtractTarGzip(archive, dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// assertNoSecrets fails if any file below dir holds checker content.
func assertNoSecrets(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), "secret-") {
			return fmt.Errorf("checker content in %s", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestCheckerIsStagedApartFromChallenge(t *testing.T) {
	dir, stage, config := checkerFixture(t, "sad-test")
	config.Challenge.Metadata.Assets = []string{"readme.txt"}
	for range 2 {
		if err := stageChallenge(dir, config); err != nil {
			t.Fatal(err)
		}
	}

	challenge := extractArchive(t, filepath.Join(stage, "sad-test.tar.gz"))
	assertNoSecrets(t, challenge)
	if fileExists(filepath.Join(challenge, "checker")) {
		t.Fatal("checker directory is in the challenge archive")
	}
	if !fileExists(filepath.Join(challenge, "app/checker/run.sh")) {
		t.Fatal("a nested directory named checker was dropped from the challenge")
	}
	assertNoSecrets(t, filepath.Join(stage, core.BEAST_STATIC_FOLDER))
	assertNoSecrets(t, filepath.Join(core.BEAST_GLOBAL_DIR, "public-assets"))

	checker := extractArchive(t, filepath.Join(stage, checkerArchive))
	for _, file := range []string{"Dockerfile", "check.sh", "lib/data.sh"} {
		if !fileExists(filepath.Join(checker, file)) {
			t.Fatalf("%s is missing from the checker archive", file)
		}
	}
	if fileExists(filepath.Join(checker, "readme.txt")) {
		t.Fatal("challenge files are in the checker archive")
	}
}

func TestStagingRejectsPublishedCheckerFiles(t *testing.T) {
	for _, test := range []struct{ name, staticDir, asset string }{
		{"asset", "", "checker/check.sh"},
		{"static dir", "checker", "check.sh"},
		{"symlink", "", "public/download.sh"},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir, _, config := checkerFixture(t, "sad-test")
			if test.name == "symlink" {
				if err := os.Mkdir(filepath.Join(dir, "public"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("../checker/check.sh", filepath.Join(dir, "public", "download.sh")); err != nil {
					t.Fatal(err)
				}
			}
			config.Challenge.Env.StaticContentDir = test.staticDir
			config.Challenge.Metadata.Assets = []string{test.asset}
			if err := stageChallenge(dir, config); err == nil || !strings.Contains(err.Error(), "part of the checker") {
				t.Fatalf("checker file was accepted as an asset: %v", err)
			}
			assertNoSecrets(t, core.BEAST_GLOBAL_DIR)
		})
	}
}

func TestRemovedCheckerLeavesNoStagedArchive(t *testing.T) {
	dir, stage, config := checkerFixture(t, "sad-test")
	if err := stageChallenge(dir, config); err != nil {
		t.Fatal(err)
	}
	config.Challenge.Checker = nil
	if err := stageChallenge(dir, config); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(stage, checkerArchive)) {
		t.Fatal("stale checker archive is still staged")
	}
}

func TestOrdinaryChallengeNamedCheckerKeepsItsArchive(t *testing.T) {
	dir, stage, config := checkerFixture(t, core.SAD_CHECKER_DIR)
	config.Challenge.Checker = nil
	if err := stageChallenge(dir, config); err != nil {
		t.Fatal(err)
	}
	if !fileExists(filepath.Join(stage, checkerArchive)) {
		t.Fatal("the challenge archive was removed as a stale checker")
	}
}

func TestCheckerNetworkSharesSingleContainer(t *testing.T) {
	network, err := checkerNetwork(&cache.Instance{ContainerID: "abc", DeploymentType: core.DEPLOYMENT_TYPES["standard_docker"]})
	if err != nil || network != "container:abc" {
		t.Fatalf("network %q, %v", network, err)
	}
}

func TestTeardownInterruptsChecks(t *testing.T) {
	failure := errors.New("no such container")
	for _, test := range []struct {
		name        string
		teardown    string // The instance torn down during the check.
		exitCode    int
		err         error
		interrupted bool
	}{
		{"failed, no teardown", "", 1, nil, false},
		{"failed, other instance", "other", 1, nil, false},
		{"failed", "mine", 137, nil, true},
		{"could not run", "mine", 0, failure, true},
		{"passed", "mine", 0, nil, false},
	} {
		result, err := checkInstance("mine", func() (cr.ExecResult, error) {
			if test.teardown != "" {
				// The teardown may finish before the checker does.
				interruptChecks(test.teardown)()
			}
			return cr.ExecResult{ExitCode: test.exitCode}, test.err
		})
		if errors.Is(err, ErrCheckInterrupted) != test.interrupted || (test.err != nil && !errors.Is(err, test.err)) || result.ExitCode != test.exitCode {
			t.Errorf("%s: exit code %d, error %v", test.name, result.ExitCode, err)
		}
	}

	done := interruptChecks("mine")
	if _, err := checkInstance("mine", func() (cr.ExecResult, error) {
		t.Error("a check started during a teardown")
		return cr.ExecResult{}, nil
	}); !errors.Is(err, ErrCheckInterrupted) {
		t.Errorf("check during a teardown: %v", err)
	}
	done()
	// A failed teardown keeps the instance, so it must stay checkable.
	if _, err := checkInstance("mine", func() (cr.ExecResult, error) { return cr.ExecResult{}, nil }); err != nil {
		t.Errorf("check after a teardown: %v", err)
	}
	if len(instanceChecks.running)+len(instanceChecks.tearingDown) != 0 {
		t.Errorf("finished checks were kept: %+v", instanceChecks.running)
	}
}

// Builds real scratch images, so it needs Docker and a dedicated PostgreSQL.
func TestCheckerImageLifecycle(t *testing.T) {
	if os.Getenv("BEAST_TEST_DOCKER") != "1" {
		t.Skip("set BEAST_TEST_DOCKER=1 and BEAST_TEST_PG_DSN to build checker images")
	}
	db := setupRedeployConfigCorrectnessDB(t)
	previous := cfg.Cfg
	cfg.Cfg = &cfg.BeastConfig{AvailableServers: map[string]cfg.AvailableServer{core.LOCALHOST: {Active: true, Host: core.LOCALHOST}}}
	t.Cleanup(func() { cfg.Cfg = previous })

	name := fmt.Sprintf("checker-life-%d", os.Getpid())
	dir, stage, config := checkerFixture(t, name)
	for file, content := range map[string]string{
		"Dockerfile":         "FROM scratch\nCOPY readme.txt /\n",
		"checker/Dockerfile": "FROM scratch\nCOPY check.sh /\n",
		"beast.toml":         "[challenge.checker]\ntimeout = 5\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	config.Challenge.Env.DockerCtx = core.DEFAULT_DOCKER_FILE
	config.Resources = cfg.Resources{CPUShares: 512, CPUsLimit: 1, Memory: 256 << 20, PidsLimit: 100}
	author := database.User{Name: "author", Email: "author@example.test"}
	if err := db.Create(&author).Error; err != nil {
		t.Fatal(err)
	}
	challenge := database.Challenge{Name: name, Format: core.BARE_CHALLENGE_TYPE_NAME, AuthorID: author.ID, Instanced: true, ServerDeployed: core.LOCALHOST}
	if err := db.Create(&challenge).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, tag := range []string{utils.EncodeID(name), utils.EncodeID(name) + "-checker"} {
			_ = exec.Command("docker", "image", "rm", tag+":latest").Run()
		}
	})
	commit := func() error {
		if err := stageChallenge(dir, config); err != nil {
			t.Fatal(err)
		}
		return commitChallenge(&challenge, *config, filepath.Join(stage, name+".tar.gz"), false)
	}
	saved := func() database.Challenge {
		var entry database.Challenge
		if err := db.First(&entry, challenge.ID).Error; err != nil {
			t.Fatal(err)
		}
		return entry
	}
	ready := func(want bool) {
		t.Helper()
		if got, err := checkerImageReady(&challenge); err != nil || got != want {
			t.Fatalf("checker ready = %v, %v; want %v", got, err, want)
		}
	}

	if err := commit(); err != nil {
		t.Fatal(err)
	}
	first := saved()
	if first.ImageId == "" || first.CheckerImageId == "" || first.ImageId == first.CheckerImageId {
		t.Fatalf("images: challenge %q, checker %q", first.ImageId, first.CheckerImageId)
	}
	ready(true)

	// A missing image must cause another commit, and must not block it.
	if err := cr.RemoveImage(first.CheckerImageId); err != nil {
		t.Fatal(err)
	}
	ready(false)
	if err := commit(); err != nil {
		t.Fatal(err)
	}
	ready(true)

	// A failed checker build must not leave a challenge that looks committed.
	if err := os.WriteFile(filepath.Join(dir, "checker/Dockerfile"), []byte("FROM scratch\nCOPY missing /\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := commit(); err == nil {
		t.Fatal("broken checker was committed")
	}
	if entry := saved(); entry.ImageId != "" || entry.CheckerImageId != "" {
		t.Fatalf("broken commit recorded images: %q, %q", entry.ImageId, entry.CheckerImageId)
	}

	if err := os.WriteFile(filepath.Join(dir, "checker/Dockerfile"), []byte("FROM scratch\nCOPY check.sh /\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := commit(); err != nil {
		t.Fatal(err)
	}
	old := saved().CheckerImageId
	config.Challenge.Checker = nil
	if err := commit(); err != nil {
		t.Fatal(err)
	}
	entry := saved()
	if entry.ImageId == "" || entry.CheckerImageId != "" {
		t.Fatalf("after removing the checker: %q, %q", entry.ImageId, entry.CheckerImageId)
	}
	challenge.CheckerImageId = old
	if exists, err := coreUtils.CheckerImageExists(&challenge); err != nil || exists {
		t.Fatalf("stale checker image: exists=%v, %v", exists, err)
	}
	challenge.CheckerImageId = ""
	if err := coreUtils.CleanupChallengeImage(&challenge); err != nil {
		t.Fatal(err)
	}
}

func TestCheckerSpawnRefusals(t *testing.T) {
	addr := os.Getenv("BEAST_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set BEAST_TEST_REDIS_ADDR and BEAST_TEST_PG_DSN to test checker spawns")
	}
	db := setupRedeployConfigCorrectnessDB(t)
	oldCache, oldMutex, oldConfig := cache.Cache, cache.CacheMutex, cfg.Cfg
	cache.Cache = redis.NewClient(&redis.Options{Addr: addr, Username: os.Getenv("BEAST_TEST_REDIS_USER"), Password: os.Getenv("BEAST_TEST_REDIS_PASSWORD")})
	cache.CacheMutex = &sync.RWMutex{}
	host := fmt.Sprintf("checker-spawn-%d", time.Now().UnixNano())
	cfg.Cfg = &cfg.BeastConfig{
		CPUShares: 1024, CPUsLimit: 1, Memory: 1 << 30, PidsLimit: 256,
		AvailableServers: map[string]cfg.AvailableServer{host: {Host: core.LOCALHOST, Active: true, PortRange: "31100:31101"}},
		InstanceConfig:   cfg.InstanceConfig{DefaultExpiration: 60, MaxInstancesPerUser: 1},
	}
	t.Cleanup(func() {
		_ = cache.Cache.Close()
		cache.Cache, cache.CacheMutex, cfg.Cfg = oldCache, oldMutex, oldConfig
	})
	// No Docker here, so the hydra network cannot be verified.
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:1")

	_, stage, _ := checkerFixture(t, "sad-spawn")
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "beast.toml"), []byte(`[challenge.metadata]
name = "sad-spawn"
type = "bare"
instanced = true
[challenge.env]
ports = [22]
[challenge.checker]
timeout = 5
`), 0600); err != nil {
		t.Fatal(err)
	}
	author := database.User{Name: "author", Email: "author@example.test"}
	if err := db.Create(&author).Error; err != nil {
		t.Fatal(err)
	}
	challenge := database.Challenge{Name: "sad-spawn", Format: "bare", AuthorID: author.ID, Instanced: true, ImageId: "image",
		Status: core.DEPLOY_STATUS["deployed"], ServerDeployed: host}
	if err := db.Create(&challenge).Error; err != nil {
		t.Fatal(err)
	}

	refused := func(key, want string) {
		t.Helper()
		if _, err := SpawnInstance("sad-spawn", host, "player", key); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("spawn error = %v, want %q", err, want)
		}
		if used := cache.Cache.Exists(context.Background(), utils.HostToKey(host)).Val(); used != 0 {
			t.Fatal("a refused spawn reserved ports")
		}
	}
	refused(" ", "SSH public key")
	refused("ssh-ed25519 key", "must be redeployed")
	if err := database.UpdateChallenge(&challenge, map[string]any{"CheckerImageId": "checker"}); err != nil {
		t.Fatal(err)
	}
	refused("ssh-ed25519 key", "verify player network")
}
