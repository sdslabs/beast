package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sdslabs/beastv4/utils"
)

const checkerChallengeTOML = `[author]
email = "author@example.com"

[challenge.metadata]
name = "box"
type = "service"
flag = "flag{unused}"
points = 100
difficulty = "easy"
instanced = true

[challenge.env]
ports = [80, 22]

[challenge.checker]
`

func setTestLimits(t *testing.T) {
	t.Helper()
	previous := Cfg
	Cfg = &BeastConfig{CPUShares: 1024, CPUsLimit: 1, Memory: 1 << 30, PidsLimit: 256}
	t.Cleanup(func() { Cfg = previous })
}

// writeCheckerChallenge writes a valid checker challenge with one replacement applied to beast.toml.
func writeCheckerChallenge(t *testing.T, old, replacement string) string {
	t.Helper()
	if !strings.Contains(checkerChallengeTOML, old) {
		t.Fatalf("fixture does not contain %q", old)
	}
	dir := filepath.Join(t.TempDir(), "box")
	if err := os.MkdirAll(filepath.Join(dir, "checker"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"beast.toml":         strings.Replace(checkerChallengeTOML, old, replacement, 1),
		"Dockerfile":         "FROM ubuntu:24.04\n",
		"public.txt":         "public",
		"checker/Dockerfile": "FROM ubuntu:24.04\n",
		"checker/check.sh":   "exit 1\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func validateDir(dir string) (BeastChallengeConfig, error) {
	config, err := LoadChallengeConfig(filepath.Join(dir, "beast.toml"))
	if err != nil {
		return config, err
	}
	return config, config.ValidateRequiredFields(dir)
}

func TestCheckerDefaultPortIsSSH(t *testing.T) {
	setTestLimits(t)
	dir := writeCheckerChallenge(t, "", "")
	config, err := validateDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if port := config.Challenge.Env.DefaultPort; port != 22 {
		t.Fatalf("validated default port %d, want 22", port)
	}

	restored, err := LoadChallengeConfig(filepath.Join(dir, "beast.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.RestoreRuntime(dir); err != nil {
		t.Fatal(err)
	}
	if port := restored.Challenge.Env.DefaultPort; port != 22 {
		t.Fatalf("restored default port %d, want 22", port)
	}
}

func TestOrdinaryDefaultPortIsUnchanged(t *testing.T) {
	setTestLimits(t)
	config, err := validateDir(writeCheckerChallenge(t, "[challenge.checker]\n", ""))
	if err != nil {
		t.Fatal(err)
	}
	if port := config.Challenge.Env.DefaultPort; port != 80 {
		t.Fatalf("default port %d, want the first port", port)
	}
}

func TestCheckerRejections(t *testing.T) {
	setTestLimits(t)
	const section = "[challenge.checker]\n"
	tests := []struct{ name, old, new, want string }{
		{"not instanced", "instanced = true", "instanced = false", "requires instanced"},
		{"static", `type = "service"`, `type = "static"`, "static challenges cannot"},
		{"no ssh port", "ports = [80, 22]", "ports = [80]", "default port 22"},
		{"other default port", "ports = [80, 22]", "ports = [80, 22]\ndefault_port = 80", "requires default_port = 22"},
		{"udp", "ports = [80, 22]", "ports = [80, 22]\ntraffic = \"udp\"", "tcp"},
		{"reserved name", `name = "box"`, `name = "checker"`, "cannot be named"},
		{"negative timeout", section, section + "timeout = -1\n", "between 1 and 120"},
		{"long timeout", section, section + "timeout = 121\n", "between 1 and 120"},
		{"unknown field", section, section + "network = \"host\"\n", "network"},
		{"published checker", "instanced = true", "instanced = true\nassets = [\"checker/check.sh\"]", "would publish the checker"},
		{"published by static_dir", "[challenge.env]", "assets = [\"check.sh\"]\n[challenge.env]\nstatic_dir = \"checker\"", "would publish the checker"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := validateDir(writeCheckerChallenge(t, test.old, test.new))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected %q error, got %v", test.want, err)
			}
		})
	}
	for _, name := range []string{"Dockerfile", "check.sh"} {
		t.Run("missing "+name, func(t *testing.T) {
			dir := writeCheckerChallenge(t, "", "")
			if err := os.Remove(filepath.Join(dir, "checker", name)); err != nil {
				t.Fatal(err)
			}
			if _, err := validateDir(dir); err == nil || !strings.Contains(err.Error(), "invalid checker file") {
				t.Fatalf("expected missing file error, got %v", err)
			}
		})
	}
	t.Run("checker outside the challenge", func(t *testing.T) {
		dir := writeCheckerChallenge(t, "", "")
		checker := filepath.Join(dir, "checker")
		outside := filepath.Join(filepath.Dir(dir), "outside")
		if err := os.Rename(checker, outside); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, checker); err != nil {
			t.Fatal(err)
		}
		if _, err := validateDir(dir); err == nil || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("expected escape error, got %v", err)
		}
	})
	t.Run("assets beside the checker stay allowed", func(t *testing.T) {
		if _, err := validateDir(writeCheckerChallenge(t, "instanced = true", "instanced = true\nassets = [\"public.txt\"]")); err != nil {
			t.Fatal(err)
		}
	})
}

func TestCheckerComposeRestoresFromLegacyStage(t *testing.T) {
	setTestLimits(t)
	source, err := filepath.Abs("../../_examples/sad-compose-redis")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validateDir(source); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(t.TempDir(), "sad-compose-redis")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := utils.Tar(source, stage, nil); err != nil {
		t.Fatal(err)
	}
	restored, err := LoadChallengeConfig(filepath.Join(source, "beast.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.RestoreRuntime(stage); err != nil {
		t.Fatal(err)
	}
	if got := restored.Challenge.Env.DefaultPortVar; got != "SSH_PORT" {
		t.Fatalf("restored port variable %q, want SSH_PORT", got)
	}

	// sudo is off unless the challenge asks for it.
	restored.Challenge.Checker.Sudo = false
	if err := restored.RestoreRuntime(stage); err == nil || !strings.Contains(err.Error(), "no-new-privileges") {
		t.Fatalf("expected a no-new-privileges error without sudo, got %v", err)
	}

	// The same stage without a checker must fall back to the strict rules.
	restored.Challenge.Checker = nil
	if err := restored.RestoreRuntime(stage); err == nil {
		t.Fatal("ordinary challenge accepted a checker compose file")
	}
}
