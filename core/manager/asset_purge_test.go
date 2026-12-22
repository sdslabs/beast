package manager

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sdslabs/beastv4/core"
)

func TestUnstageRemovesPublicAssetsWithoutStaging(t *testing.T) {
	old := core.BEAST_GLOBAL_DIR
	core.BEAST_GLOBAL_DIR = t.TempDir()
	defer func() { core.BEAST_GLOBAL_DIR = old }()
	for _, staged := range []bool{false, true} {
		public := filepath.Join(core.BEAST_GLOBAL_DIR, "public-assets", "purged")
		if err := os.MkdirAll(public, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(public, "asset.txt"), []byte("public"), 0644); err != nil {
			t.Fatal(err)
		}
		stage := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, "purged")
		if staged {
			if err := os.MkdirAll(stage, 0755); err != nil {
				t.Fatal(err)
			}
		}
		if err := unstageChallenge("purged"); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{public, stage} {
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("purge left %s: %v", path, err)
			}
		}
	}
}

func TestUnstageRejectsInvalidNameBeforeRemovingFiles(t *testing.T) {
	old := core.BEAST_GLOBAL_DIR
	core.BEAST_GLOBAL_DIR = t.TempDir()
	defer func() { core.BEAST_GLOBAL_DIR = old }()
	sentinel := filepath.Join(core.BEAST_GLOBAL_DIR, "sentinel")
	if err := os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", ".", "..", "../sentinel", "/tmp/challenge", "a/b"} {
		if err := unstageChallenge(name); err == nil {
			t.Fatalf("accepted invalid name %q", name)
		}
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatal(err)
	}
}
