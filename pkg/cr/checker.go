package cr

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/sdslabs/beastv4/utils"
)

const (
	// CheckerTimeoutExitCode is reported when a checker runs out of time.
	CheckerTimeoutExitCode = 124
	// CheckerOutputLimit bounds the output kept from a checker. The rest is
	// discarded, so a noisy checker neither fails nor fills Beast's memory.
	CheckerOutputLimit = 64 << 10

	checkerEntryPoint = "/check/check.sh"
	checkerMemory     = "256m"
	checkerCPUs       = "0.5"
	checkerPidsLimit  = "128"

	checkerDeadlineLabel = "beast.checker.deadline"
	// Time past a checker's timeout for its runner to stop and remove it.
	checkerRemovalGrace = 2 * time.Minute
)

type CheckerConfig struct {
	ImageID      string
	InstanceID   string
	Network      string
	PIDContainer string
	Timeout      time.Duration
}

func (config CheckerConfig) Validate() error {
	if config.ImageID == "" || config.InstanceID == "" || config.Network == "" {
		return errors.New("checker image, instance and network are required")
	}
	if config.Timeout < time.Second {
		return fmt.Errorf("checker timeout %s is shorter than one second", config.Timeout)
	}
	return nil
}

func NewCheckerName(instanceID string) string {
	return fmt.Sprintf("beast-checker-%s-%s", instanceID, uuid.NewString()[:8])
}

// CheckerRunArgs returns the docker arguments that run a checker isolated from
// the host. It is a separate container, so the player's root cannot tamper with it.
func CheckerRunArgs(name string, config CheckerConfig) []string {
	args := []string{
		"run", "--rm", "--pull", "never",
		"--name", name,
		"--network", config.Network,
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--read-only", "--tmpfs", "/tmp",
		"--memory", checkerMemory,
		"--cpus", checkerCPUs,
		"--pids-limit", checkerPidsLimit,
		"--log-driver", "none",
		"--label", "beast.instance=true",
		"--label", "beast.instance.id=" + config.InstanceID,
		"--label", "beast.checker=true",
		"--label", fmt.Sprintf("%s=%d", checkerDeadlineLabel, time.Now().Add(config.Timeout+checkerRemovalGrace).Unix()),
	}
	if config.PIDContainer != "" {
		// Reading other users' /proc entries needs these two capabilities, and
		// only root gets them. They also keep the player out of the checker's own
		// /proc entries: the kernel refuses callers with fewer capabilities. A
		// non-root checker would have none, and a player could take on its UID.
		args = append(args, "--pid", "container:"+config.PIDContainer,
			"--user", "0:0",
			"--cap-add", "SYS_PTRACE",
			"--cap-add", "DAC_READ_SEARCH",
		)
	}
	return append(args, "--entrypoint", checkerEntryPoint, config.ImageID)
}

// CheckerStartError separates a checker that could not run from one that ran
// and failed. Docker reserves 125-127 for the former.
func CheckerStartError(result ExecResult) error {
	switch result.ExitCode {
	case 125, 126, 127:
		return fmt.Errorf("checker could not run (exit code %d): %s", result.ExitCode, strings.TrimSpace(result.Stderr))
	default:
		return nil
	}
}

// RemoveCheckerWith force-removes a checker that may still be running.
func RemoveCheckerWith(docker DockerRunner, name string) error {
	output, err := docker("rm", "--force", name)
	if err != nil && !strings.Contains(output, "No such container") {
		return fmt.Errorf("remove checker %s: %w: %s", name, err, strings.TrimSpace(output))
	}
	return nil
}

// RemoveOverdueCheckers removes local checkers that outlived their deadline.
func RemoveOverdueCheckers() error {
	return RemoveOverdueCheckersWith(runLocalDocker, time.Now())
}

// RemoveOverdueCheckersWith removes checkers that their runner failed to remove,
// even while the player's instance is still active. The deadline is a label on
// the container, so this also covers a restarted Beast and a container that
// Docker created only after its removal was attempted.
func RemoveOverdueCheckersWith(docker DockerRunner, now time.Time) error {
	output, err := docker("ps", "--all", "--no-trunc", "--filter", "label=beast.checker=true",
		"--format", `{{.ID}} {{.Label "`+checkerDeadlineLabel+`"}}`)
	if err != nil {
		return fmt.Errorf("list checkers: %w: %s", err, strings.TrimSpace(output))
	}
	var failures []error
	for _, line := range strings.Split(output, "\n") {
		id, label, _ := strings.Cut(strings.TrimSpace(line), " ")
		if id == "" {
			continue
		}
		// Checkers without a valid deadline predate this label.
		if deadline, err := strconv.ParseInt(label, 10, 64); err == nil && now.Unix() <= deadline {
			continue
		}
		failures = append(failures, RemoveCheckerWith(docker, id))
	}
	return errors.Join(failures...)
}

// RunChecker runs a checker image to completion. An error means that the check
// did not happen; a failed or timed out check is a nonzero exit code.
func RunChecker(config CheckerConfig) (ExecResult, error) {
	if err := config.Validate(); err != nil {
		return ExecResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), config.Timeout)
	defer cancel()

	name := NewCheckerName(config.InstanceID)
	stdout := &cappedBuffer{remaining: CheckerOutputLimit / 2}
	stderr := &cappedBuffer{remaining: CheckerOutputLimit / 2}
	command := exec.CommandContext(ctx, "docker", CheckerRunArgs(name, config)...)
	utils.ConfigureCommandProcess(command)
	command.Stdout = stdout
	command.Stderr = stderr

	err := command.Run()
	result := ExecResult{
		Stdout:    stdout.String(),
		Stderr:    stderr.String(),
		Truncated: stdout.Truncated() || stderr.Truncated(),
	}
	if err == nil {
		return result, nil
	}
	// Only the docker client was killed; the container needs its own removal.
	if ctx.Err() != nil {
		result.ExitCode = CheckerTimeoutExitCode
		return result, RemoveCheckerWith(runLocalDocker, name)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return result, fmt.Errorf("start checker: %w", err)
	}
	result.ExitCode = exitErr.ExitCode()
	if result.ExitCode < 0 {
		return result, errors.Join(fmt.Errorf("docker client was killed while running checker: %w", err),
			RemoveCheckerWith(runLocalDocker, name))
	}
	return result, CheckerStartError(result)
}
