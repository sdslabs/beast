package manager

import (
	"path/filepath"
	"testing"

	"github.com/sdslabs/beastv4/core"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/utils"
)

func TestStagedComposePortsWithoutSourceTree(t *testing.T) {
	prev, previousConfig := core.BEAST_GLOBAL_DIR, cfg.Cfg
	defer func() { core.BEAST_GLOBAL_DIR, cfg.Cfg = prev, previousConfig }()
	core.BEAST_GLOBAL_DIR = t.TempDir()
	cfg.Cfg = &cfg.BeastConfig{AllowedBaseImages: []string{"ubuntu:24.04", "debian:bookworm"}, CPUShares: 1024, CPUsLimit: 1, Memory: 1 << 30, PidsLimit: 256}
	for _, name := range []string{"instanced-compose", "compose-type"} {
		t.Run(name, func(t *testing.T) {
			dir, err := filepath.Abs(filepath.Join("../../_examples", name))
			if err != nil {
				t.Fatal(err)
			}
			c, err := cfg.LoadChallengeConfig(filepath.Join(dir, "beast.toml"))
			if err != nil {
				t.Fatal(err)
			}
			if err := c.ValidateRequiredFields(dir); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := stageChallenge(dir, &c); err != nil {
					t.Fatal(err)
				}
			}
			stage := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, name)
			if err := utils.ExtractTarGzip(filepath.Join(stage, name+".tar.gz"), filepath.Join(t.TempDir(), "build")); err != nil {
				t.Fatal(err)
			}
			staged, err := cfg.LoadChallengeConfig(filepath.Join(stage, "beast.toml"))
			if err != nil {
				t.Fatal(err)
			}
			if err := staged.Challenge.Env.LoadStagedComposePorts(stage); err != nil {
				t.Fatal(err)
			}
			if staged.Challenge.Env.DefaultPortVar != c.Challenge.Env.DefaultPortVar {
				t.Fatal("staged default port differs from validated port")
			}
		})
	}
}
