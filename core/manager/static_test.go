package manager

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sdslabs/beastv4/core"
	cfg "github.com/sdslabs/beastv4/core/config"
)

func TestStaticRestagePublishesOnlyDeclaredFiles(t *testing.T) {
	old := core.BEAST_GLOBAL_DIR
	core.BEAST_GLOBAL_DIR = t.TempDir()
	defer func() { core.BEAST_GLOBAL_DIR = old }()
	src := t.TempDir()
	for _, name := range []string{"beast.toml", "download.zip", "secret"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var c cfg.BeastChallengeConfig
	c.Challenge.Metadata.Type = core.STATIC_CHALLENGE_TYPE_NAME
	c.Challenge.Metadata.Assets = []string{"download.zip"}
	if err := stageChallenge(src, &c); err != nil {
		t.Fatal(err)
	}
	public := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, filepath.Base(src), core.BEAST_STATIC_FOLDER)
	files, err := os.ReadDir(public)
	if err != nil || len(files) != 1 || files[0].Name() != "download.zip" {
		t.Fatalf("public files: %v, %v", files, err)
	}
	c.Challenge.Metadata.Assets = nil
	if err := stageChallenge(src, &c); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(public, "download.zip")); !os.IsNotExist(err) {
		t.Fatalf("withdrawn asset still available: %v", err)
	}
}
