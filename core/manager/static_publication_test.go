package manager

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/sdslabs/beastv4/core"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
)

func TestPublicMountSurvivesRestagingWithRestrictiveUmask(t *testing.T) {
	if os.Getenv("BEAST_TEST_PUBLIC_UMASK") != "1" {
		cmd := exec.Command("sh", "-c", `umask 077; exec "$@"`, "sh", os.Args[0], "-test.run=^TestPublicMountSurvivesRestagingWithRestrictiveUmask$")
		cmd.Env = append(os.Environ(), "BEAST_TEST_PUBLIC_UMASK=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("umask subprocess: %v\n%s", err, output)
		}
		return
	}
	old := core.BEAST_GLOBAL_DIR
	core.BEAST_GLOBAL_DIR = t.TempDir()
	defer func() { core.BEAST_GLOBAL_DIR = old }()
	mounts, err := staticContentMounts()
	if err != nil {
		t.Fatal(err)
	}
	if len(mounts) != 1 {
		t.Fatalf("expected one stable mount: %v", mounts)
	}
	var root string
	for source, target := range mounts {
		root = source
		if target != core.BEAST_STAGING_AREA_MOUNT_POINT {
			t.Fatalf("mount target: %s", target)
		}
	}
	before, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	checkMode := func(path string, want os.FileMode) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Fatalf("%s mode %o, want %o", path, info.Mode().Perm(), want)
		}
	}
	for _, name := range []string{"first", "second", "first"} {
		src := t.TempDir()
		if err := os.Mkdir(filepath.Join(src, "nested"), 0700); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{"beast.toml", "Dockerfile", "secret", "nested/download"} {
			if err := os.WriteFile(filepath.Join(src, file), []byte(name), 0600); err != nil {
				t.Fatal(err)
			}
		}
		stage := filepath.Join(core.BEAST_GLOBAL_DIR, "staging", name)
		if err := os.MkdirAll(stage, 0700); err != nil {
			t.Fatal(err)
		}
		c := cfg.Challenge{}
		c.Metadata.Assets = []string{"nested/download"}
		if err := stageAssets(src, stage, c); err != nil {
			t.Fatal(err)
		}
		for _, public := range []string{filepath.Join(stage, core.BEAST_STATIC_FOLDER), filepath.Join(root, name, core.BEAST_STATIC_FOLDER)} {
			checkMode(public, 0755)
			checkMode(filepath.Join(public, "nested"), 0755)
			checkMode(filepath.Join(public, "nested/download"), 0644)
			entries, err := os.ReadDir(public)
			if err != nil || len(entries) != 1 || entries[0].Name() != "nested" {
				t.Fatalf("non-public content: %v, %v", entries, err)
			}
		}
		checkMode(filepath.Join(root, name), 0755)
		c.Metadata.Assets = nil
		if err := stageAssets(src, stage, c); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(root, name, "static/nested/download")); !os.IsNotExist(err) {
			t.Fatalf("withdrawn asset remains: %v", err)
		}
	}
	after, err := os.Stat(root)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("mount root replaced: %v", err)
	}
	checkMode(root, 0755)
}

func TestPublicAssetsPublishThenPurge(t *testing.T) {
	old := core.BEAST_GLOBAL_DIR
	core.BEAST_GLOBAL_DIR = t.TempDir()
	t.Cleanup(func() { core.BEAST_GLOBAL_DIR = old })
	root := filepath.Join(core.BEAST_GLOBAL_DIR, "public-assets")
	for _, name := range []string{"first", "current"} {
		stage := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, name)
		if err := os.MkdirAll(stage, 0700); err != nil {
			t.Fatal(err)
		}
		src := t.TempDir()
		if err := os.WriteFile(filepath.Join(src, "download"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		c := cfg.Challenge{}
		c.Metadata.Assets = []string{"download"}
		if err := stageAssets(src, stage, c); err != nil {
			t.Fatal(err)
		}
	}
	before, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"current", "first"} {
		if err := unstageChallenge(name); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatalf("published asset survived purge of %s: %v", name, err)
		}
		if name == "current" {
			if _, err := os.Stat(filepath.Join(root, "first", core.BEAST_STATIC_FOLDER, "download")); err != nil {
				t.Fatalf("purge removed unrelated publication: %v", err)
			}
		}
	}
	after, err := os.Stat(root)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("purge replaced root: %v", err)
	}
}

func TestStartupReconcilesPublicAssets(t *testing.T) {
	old := core.BEAST_GLOBAL_DIR
	core.BEAST_GLOBAL_DIR = t.TempDir()
	t.Cleanup(func() { core.BEAST_GLOBAL_DIR = old })
	root := filepath.Join(core.BEAST_GLOBAL_DIR, "public-assets")
	write := func(path, contents string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"healthy", "db-orphan", "missing-stage", "missing-config"} {
		write(filepath.Join(root, name, core.BEAST_STATIC_FOLDER, "stale"), "old")
	}
	stage := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, "healthy")
	write(filepath.Join(stage, core.CHALLENGE_CONFIG_FILE_NAME), "[challenge.metadata]\nassets = [\"download\"]\n")
	write(filepath.Join(stage, core.BEAST_STATIC_FOLDER, "download"), "public")
	write(filepath.Join(stage, core.BEAST_STATIC_FOLDER, "unselected-secret"), "private")
	write(filepath.Join(stage, "build.tar"), "private build")
	write(filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, "missing-config", core.BEAST_STATIC_FOLDER, "old"), "old")
	before, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	challenges := []database.Challenge{{Name: "healthy"}, {Name: "missing-stage"}, {Name: "missing-config"}}
	if err := reconcilePublicAssets(challenges); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(root)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("reconciliation replaced root: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != "healthy" {
		t.Fatalf("orphan publication directories survived: %v, %v", entries, err)
	}
	var files []string
	if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			relative, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			files = append(files, relative)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0] != filepath.Join("healthy", core.BEAST_STATIC_FOLDER, "download") {
		t.Fatalf("unexpected public contents after startup: %v", files)
	}
	// Invalid config/selected assets abort before modifying healthy data or
	// sweeping children. A DB error never calls this helper at all.
	for _, config := range []string{"[invalid", "[challenge.metadata]\nassets = [\"absent\"]\n"} {
		write(filepath.Join(stage, core.CHALLENGE_CONFIG_FILE_NAME), config)
		write(filepath.Join(root, "do-not-sweep", "sentinel"), "keep")
		if err := reconcilePublicAssets(challenges); err == nil {
			t.Fatal("invalid stage unexpectedly reconciled")
		}
		for _, path := range []string{filepath.Join(root, "healthy", core.BEAST_STATIC_FOLDER, "download"), filepath.Join(root, "do-not-sweep", "sentinel")} {
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("failed reconciliation destroyed %s: %v", path, err)
			}
		}
	}
}
