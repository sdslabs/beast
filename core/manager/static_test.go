package manager

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sdslabs/beastv4/core"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
)

func TestGetStaticContentDirAndStageDeclaredAssets(t *testing.T) {
	tmpGlobal := t.TempDir()
	prevGlobal := core.BEAST_GLOBAL_DIR
	core.BEAST_GLOBAL_DIR = tmpGlobal
	defer func() { core.BEAST_GLOBAL_DIR = prevGlobal }()

	challDir := filepath.Join(t.TempDir(), "my-service")
	if err := os.MkdirAll(filepath.Join(challDir, "public"), 0755); err != nil {
		t.Fatalf("mkdir public: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(challDir, "files"), 0755); err != nil {
		t.Fatalf("mkdir files: %v", err)
	}
	if err := os.WriteFile(filepath.Join(challDir, "Dockerfile"), []byte("FROM ubuntu:24.04\n"), 0644); err != nil {
		t.Fatalf("write Dockerfile: %v", err)
	}
	if err := os.WriteFile(filepath.Join(challDir, "pwn_me.c"), []byte("int main(){}"), 0644); err != nil {
		t.Fatalf("write pwn_me.c: %v", err)
	}
	if err := os.WriteFile(filepath.Join(challDir, "files", "dist.bin"), []byte("bin"), 0644); err != nil {
		t.Fatalf("write dist.bin: %v", err)
	}

	// Empty static_dir resolves to challenge root, NOT public/.
	rootToml := `
[challenge.metadata]
name = "my-service"
type = "service"
flag = "CTF{ok}"
assets = ["pwn_me.c"]

[challenge.env]
docker_context = "Dockerfile"
ports = [10001]
static_dir = ""
`
	rootTomlPath := filepath.Join(challDir, core.CHALLENGE_CONFIG_FILE_NAME)
	if err := os.WriteFile(rootTomlPath, []byte(rootToml), 0644); err != nil {
		t.Fatalf("write beast.toml: %v", err)
	}

	gotDir, err := GetStaticContentDir(rootTomlPath, challDir)
	if err != nil {
		t.Fatalf("GetStaticContentDir failed: %v", err)
	}
	absChallDir, _ := filepath.Abs(challDir)
	if gotDir != absChallDir {
		t.Fatalf("expected static dir %q when static_dir=\"\", got %q", absChallDir, gotDir)
	}

	// stageChallenge with static_dir="" stages declared assets into staging/<challenge>/ without creating static/ or public/,
	// and builds the tar archive including Dockerfile.
	rootCfg := cfg.BeastChallengeConfig{
		Challenge: cfg.Challenge{
			Metadata: cfg.ChallengeMetadata{
				Name:   "my-service",
				Type:   core.SERVICE_CHALLENGE_TYPE_NAME,
				Flag:   "CTF{ok}",
				Assets: []string{"pwn_me.c"},
			},
			Env: cfg.ChallengeEnv{
				DockerCtx:        "Dockerfile",
				Ports:            []uint32{10001},
				StaticContentDir: "",
			},
		},
	}
	if err := stageChallenge(challDir, &rootCfg); err != nil {
		t.Fatalf("stageChallenge failed: %v", err)
	}

	stagingRoot := filepath.Join(tmpGlobal, core.BEAST_STAGING_DIR, "my-service")
	if _, err := os.Stat(filepath.Join(stagingRoot, "pwn_me.c")); err != nil {
		t.Fatalf("expected pwn_me.c staged directly in %s: %v", stagingRoot, err)
	}
	if _, err := os.Stat(filepath.Join(stagingRoot, "my-service.tar.gz")); err != nil {
		t.Fatalf("expected tar archive in staging dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stagingRoot, "static")); !os.IsNotExist(err) {
		t.Fatalf("expected no staging/static directory, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(stagingRoot, "public")); !os.IsNotExist(err) {
		t.Fatalf("expected no staging/public directory, got err=%v", err)
	}

	// Non-empty static_dir="files" stages files under staging/<challenge>/files.
	if err := CopyToStaticContent("my-service", "files", filepath.Join(challDir, "files")); err != nil {
		t.Fatalf("CopyToStaticContent failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stagingRoot, "files", "dist.bin")); err != nil {
		t.Fatalf("expected dist.bin staged under staging/files: %v", err)
	}
}

func TestCheckStaticChallengeRespectsStaticDir(t *testing.T) {
	tmpGlobal := t.TempDir()
	prevGlobal := core.BEAST_GLOBAL_DIR
	core.BEAST_GLOBAL_DIR = tmpGlobal
	defer func() { core.BEAST_GLOBAL_DIR = prevGlobal }()

	stagingDir := filepath.Join(tmpGlobal, core.BEAST_STAGING_DIR, "static-root")
	if err := os.MkdirAll(filepath.Join(stagingDir, "static"), 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(stagingDir, core.CHALLENGE_CONFIG_FILE_NAME), []byte("[challenge.env]\nstatic_dir = \"\"\n"), 0644); err != nil {
		t.Fatalf("write beast.toml: %v", err)
	}
	// Put asset only inside legacy static/ dir — CheckStaticChallenge must fail because static_dir = "".
	if err := os.WriteFile(filepath.Join(stagingDir, "static", "backdoor.png"), []byte("png"), 0644); err != nil {
		t.Fatalf("write static asset: %v", err)
	}

	chall := database.Challenge{
		Name:   "static-root",
		Assets: "backdoor.png",
	}
	if err := CheckStaticChallenge(chall); err == nil {
		t.Fatalf("expected CheckStaticChallenge to fail when asset only exists in static/ and static_dir=\"\"")
	}

	// Put asset at staging root — CheckStaticChallenge must pass.
	if err := os.WriteFile(filepath.Join(stagingDir, "backdoor.png"), []byte("png"), 0644); err != nil {
		t.Fatalf("write root asset: %v", err)
	}
	if err := CheckStaticChallenge(chall); err != nil {
		t.Fatalf("expected CheckStaticChallenge to pass with root asset, got: %v", err)
	}
}
