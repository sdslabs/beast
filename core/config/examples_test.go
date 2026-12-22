package config

import (
	"path/filepath"
	"testing"
)

func TestMaintainedExamplesValidate(t *testing.T) {
	previous := Cfg
	Cfg = &BeastConfig{
		AllowedBaseImages: []string{"ubuntu:24.04", "debian:bookworm"},
		CPUShares:         1024,
		CPUsLimit:         1,
		Memory:            1 << 30,
		PidsLimit:         256,
	}
	defer func() { Cfg = previous }()

	examplesRoot := filepath.Join("..", "..", "_examples")
	paths, err := filepath.Glob(filepath.Join(examplesRoot, "*", "beast.toml"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("find example challenges: %v (%d found)", err, len(paths))
	}
	for _, configPath := range paths {
		challengeDir := filepath.Dir(configPath)
		t.Run(filepath.Base(challengeDir), func(t *testing.T) {
			configuration, err := LoadChallengeConfig(configPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := configuration.ValidateRequiredFields(challengeDir); err != nil {
				t.Fatal(err)
			}
			if configuration.Challenge.Metadata.Name != filepath.Base(challengeDir) {
				t.Fatal("deployment requires the metadata name to match the directory")
			}
		})
	}
}
