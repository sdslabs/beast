package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/sdslabs/beastv4/utils"
)

func TestRestoreLegacyComposeStage(t *testing.T) {
	previous := Cfg
	Cfg = &BeastConfig{CPUShares: 1024, CPUsLimit: 1, Memory: 1 << 30, PidsLimit: 256}
	defer func() { Cfg = previous }()
	source, err := filepath.Abs("../../_examples/compose-type")
	if err != nil {
		t.Fatal(err)
	}
	config, err := LoadChallengeConfig(filepath.Join(source, "beast.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Challenge.Env.ExtractPortsCompose(source); err != nil {
		t.Fatal(err)
	}
	want := append([]string(nil), config.Challenge.Env.PortVariables...)
	stage := filepath.Join(t.TempDir(), "compose-type")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := utils.Tar(source, stage, nil); err != nil {
		t.Fatal(err)
	}
	config.Challenge.Env.PortVariables = nil
	if err := config.RestoreRuntime(stage); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(config.Challenge.Env.PortVariables, want) {
		t.Fatalf("restored ports: %v, want %v", config.Challenge.Env.PortVariables, want)
	}
	// A legacy stage with an unpacked Compose project is also recoverable.
	unpacked := filepath.Join(t.TempDir(), "compose-type")
	if err := utils.ExtractTarGzip(filepath.Join(stage, "compose-type.tar.gz"), unpacked); err != nil {
		t.Fatal(err)
	}
	config.Challenge.Env.PortVariables = nil
	if err := config.RestoreRuntime(unpacked); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(config.Challenge.Env.PortVariables, want) {
		t.Fatalf("unpacked ports: %v, want %v", config.Challenge.Env.PortVariables, want)
	}
	config.Challenge.Env.DefaultPortVar = "UNKNOWN_PORT"
	if err := config.RestoreRuntime(stage); err == nil || !strings.Contains(err.Error(), "restage") {
		t.Fatalf("expected actionable validation error: %v", err)
	}
}

func TestLegacyComposeStageMissingOrUnsafeInputs(t *testing.T) {
	for _, compose := range []string{"compose.yml", "../outside.yml"} {
		t.Run(compose, func(t *testing.T) {
			env := ChallengeEnv{DockerCompose: compose}
			err := env.loadStagedComposePorts(t.TempDir())
			if err == nil || !strings.Contains(err.Error(), "restage") || !strings.Contains(err.Error(), "compose-ports.json") {
				t.Fatalf("expected actionable recovery error: %v", err)
			}
		})
	}
}

func TestLegacyComposeStageRejectsCorruptArchive(t *testing.T) {
	stage := filepath.Join(t.TempDir(), "legacy")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "legacy.tar.gz"), []byte("not an archive"), 0600); err != nil {
		t.Fatal(err)
	}
	env := ChallengeEnv{DockerCompose: "compose.yml"}
	if err := env.loadStagedComposePorts(stage); err == nil || !strings.Contains(err.Error(), "restage") {
		t.Fatalf("expected actionable archive error: %v", err)
	}
}

func TestMalformedComposeMetadataDoesNotFallBack(t *testing.T) {
	stage := t.TempDir()
	if err := os.WriteFile(filepath.Join(stage, "compose-ports.json"), []byte(`not json`), 0600); err != nil {
		t.Fatal(err)
	}
	env := ChallengeEnv{DockerCompose: "compose.yml"}
	if err := env.loadStagedComposePorts(stage); err == nil {
		t.Fatal("malformed metadata accepted")
	}
}
