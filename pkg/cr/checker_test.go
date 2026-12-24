package cr

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCheckerRunArgs(t *testing.T) {
	config := CheckerConfig{ImageID: "image", InstanceID: "abc", Network: "internal", Timeout: time.Second}
	args := CheckerRunArgs("name", config)
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--rm", "--pull never", "--name name", "--network internal", "--cap-drop ALL",
		"--security-opt no-new-privileges", "--read-only", "--memory 256m", "--pids-limit 128",
		"--log-driver none", "--label beast.instance.id=abc", "--entrypoint /check/check.sh image",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %q", want, joined)
		}
	}
	if slices.Contains(args, "--cap-add") || slices.Contains(args, "--pid") || slices.Contains(args, "--user") {
		t.Errorf("checker got extra privileges without share_pid: %v", args)
	}
	config.PIDContainer = "player"
	if joined := strings.Join(CheckerRunArgs("name", config), " "); !strings.Contains(joined, "--pid container:player --user 0:0") {
		t.Errorf("missing PID namespace or root user in %q", joined)
	}
}

func TestCheckerConfigValidate(t *testing.T) {
	valid := CheckerConfig{ImageID: "image", InstanceID: "abc", Network: "net", Timeout: time.Second}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	noImage, noNetwork, noTimeout := valid, valid, valid
	noImage.ImageID, noNetwork.Network, noTimeout.Timeout = "", "", 0
	for _, config := range []CheckerConfig{noImage, noNetwork, noTimeout} {
		if config.Validate() == nil {
			t.Errorf("accepted %+v", config)
		}
	}
}

func TestCheckerStartError(t *testing.T) {
	for code, wantError := range map[int]bool{0: false, 1: false, 124: false, 125: true, 126: true, 127: true, 137: false} {
		if err := CheckerStartError(ExecResult{ExitCode: code}); (err != nil) != wantError {
			t.Errorf("exit code %d: error = %v", code, err)
		}
	}
}

func TestRemoveCheckerIgnoresMissingContainer(t *testing.T) {
	gone := func(...string) (string, error) {
		return "Error response from daemon: No such container: x", errors.New("exit 1")
	}
	if err := RemoveCheckerWith(gone, "x"); err != nil {
		t.Fatal(err)
	}
	broken := func(...string) (string, error) { return "daemon down", errors.New("exit 1") }
	if err := RemoveCheckerWith(broken, "x"); err == nil {
		t.Fatal("removal failure was hidden")
	}
}

func TestRemoveOverdueCheckers(t *testing.T) {
	now := time.Unix(1000, 0)
	var removed []string
	docker := func(arguments ...string) (string, error) {
		if arguments[0] == "ps" {
			return "running 1000\noverdue 999\nstuck 1\nunlabelled \n", nil
		}
		id := arguments[len(arguments)-1]
		removed = append(removed, id)
		if id == "stuck" {
			return "daemon busy", errors.New("exit 1")
		}
		return "", nil
	}
	err := RemoveOverdueCheckersWith(docker, now)
	if err == nil || !strings.Contains(err.Error(), "stuck") {
		t.Errorf("removal failure was hidden: %v", err)
	}
	if want := []string{"overdue", "stuck", "unlabelled"}; !slices.Equal(removed, want) {
		t.Errorf("removed %v, want %v", removed, want)
	}
	down := func(...string) (string, error) { return "", errors.New("no route") }
	if RemoveOverdueCheckersWith(down, now) == nil {
		t.Error("an unreachable worker was reported as clean")
	}
}

func buildTestChecker(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	dockerfile := "FROM redis:7\nCOPY check.sh /check/check.sh\n"
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "check.sh"), []byte("#!/bin/sh\n"+script+"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "check.sh"), 0755); err != nil {
		t.Fatal(err)
	}
	tag := fmt.Sprintf("beast-v2test-checker-%d", time.Now().UnixNano())
	if output, err := exec.Command("docker", "build", "-q", "-t", tag, dir).CombinedOutput(); err != nil {
		t.Fatalf("build checker: %v: %s", err, output)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rmi", "-f", tag).Run() })
	return tag
}

func TestRunCheckerIntegration(t *testing.T) {
	if os.Getenv("BEAST_TEST_DOCKER") != "1" {
		t.Skip("set BEAST_TEST_DOCKER=1 to run Docker container integration tests")
	}
	for _, test := range []struct {
		name, script string
		timeout      time.Duration
		exitCode     int
		wantError    bool
	}{
		{"pass", "echo solved", 30 * time.Second, 0, false},
		{"fail", "echo nope >&2; exit 3", 30 * time.Second, 3, false},
		{"noisy", "head -c 1000000 /dev/zero | tr '\\0' x; exit 4", 30 * time.Second, 4, false},
		{"read-only", "touch /owned && exit 0; exit 5", 30 * time.Second, 5, false},
		{"missing command", "exec /does-not-exist", 30 * time.Second, 127, true},
		{"timeout", "trap '' TERM; while :; do sleep 1; done", 3 * time.Second, CheckerTimeoutExitCode, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			instance := fmt.Sprintf("v2test%d", time.Now().UnixNano())
			result, err := RunChecker(CheckerConfig{
				ImageID: buildTestChecker(t, test.script), InstanceID: instance, Network: "none", Timeout: test.timeout,
			})
			if (err != nil) != test.wantError || result.ExitCode != test.exitCode {
				t.Fatalf("result = %+v, error = %v", result.ExitCode, err)
			}
			if test.name == "noisy" && (!result.Truncated || len(result.Stdout) != CheckerOutputLimit/2) {
				t.Fatalf("output was not capped: %d bytes", len(result.Stdout))
			}
			left, err := exec.Command("docker", "ps", "-aq", "--filter", "label=beast.instance.id="+instance).Output()
			if err != nil || len(strings.TrimSpace(string(left))) != 0 {
				t.Fatalf("checker container left behind: %q %v", left, err)
			}
		})
	}
}
