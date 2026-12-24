package remoteManager

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/pkg/cr"
	"golang.org/x/crypto/ssh"
)

const (
	// The worker's timeout sends SIGTERM first, then SIGKILL after this many seconds.
	checkerKillGraceSeconds = 5
	// The connection must outlive the checker's own timeout.
	checkerConnectionGrace = 45 * time.Second
	checkerCleanupTimeout  = 30 * time.Second
)

// RemoveOverdueCheckersRemote is cr.RemoveOverdueCheckers on a worker.
func RemoveOverdueCheckersRemote(server config.AvailableServer) error {
	return cr.RemoveOverdueCheckersWith(dockerOnServer(server), time.Now())
}

type sshConnector func(ctx context.Context) (*ssh.Client, error)

func checkerCommand(name string, checker cr.CheckerConfig) []string {
	seconds := int(math.Ceil(checker.Timeout.Seconds()))
	return append([]string{
		"timeout", "-k", strconv.Itoa(checkerKillGraceSeconds), strconv.Itoa(seconds), "docker",
	}, cr.CheckerRunArgs(name, checker)...)
}

// RunCheckerRemote is cr.RunChecker on a worker. Losing the connection is an
// error, never a failed check.
func RunCheckerRemote(server config.AvailableServer, checker cr.CheckerConfig) (cr.ExecResult, error) {
	result, err := runCheckerOver(func(ctx context.Context) (*ssh.Client, error) {
		return CreateSSHClientContext(ctx, server)
	}, checker)
	if err != nil {
		return result, fmt.Errorf("worker %s: %w", server.Host, err)
	}
	return result, nil
}

func runCheckerOver(connect sshConnector, checker cr.CheckerConfig) (cr.ExecResult, error) {
	if err := checker.Validate(); err != nil {
		return cr.ExecResult{}, err
	}
	name := cr.NewCheckerName(checker.InstanceID)
	limit := checker.Timeout + checkerKillGraceSeconds*time.Second + checkerConnectionGrace
	result, started, err := runCapped(connect, limit, checkerCommand(name, checker), cr.CheckerOutputLimit)
	if err != nil {
		err = fmt.Errorf("run checker: %w", err)
		if started {
			err = errors.Join(err, removeCheckerOver(connect, name))
		}
		return result, err
	}
	// 137 is timeout's own SIGKILL (or an OOM kill): the container may survive it.
	if result.ExitCode == cr.CheckerTimeoutExitCode || result.ExitCode == 137 {
		result.ExitCode = cr.CheckerTimeoutExitCode
		return result, removeCheckerOver(connect, name)
	}
	return result, cr.CheckerStartError(result)
}

func removeCheckerOver(connect sshConnector, name string) error {
	return cr.RemoveCheckerWith(func(arguments ...string) (string, error) {
		result, _, err := runCapped(connect, checkerCleanupTimeout, append([]string{"docker"}, arguments...), cr.CheckerOutputLimit)
		if err == nil && result.ExitCode != 0 {
			err = fmt.Errorf("exit code %d", result.ExitCode)
		}
		return result.Stdout + result.Stderr, err
	}, name)
}

// runCapped runs a command on a worker and discards output beyond the limit, so
// that a noisy command still finishes with its own exit code. started reports
// whether the command may have begun, even if an error is returned.
func runCapped(connect sshConnector, timeout time.Duration, arguments []string, outputLimit int) (result cr.ExecResult, started bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	client, err := connect(ctx)
	if err != nil {
		return result, false, err
	}
	defer client.Close()
	stopCancellation := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stopCancellation()
	session, err := client.NewSession()
	if err != nil {
		return result, false, fmt.Errorf("create SSH session: %w", sshContextError(ctx, err))
	}
	defer session.Close()

	stdout := &cappedCommandBuffer{remaining: outputLimit / 2}
	stderr := &cappedCommandBuffer{remaining: outputLimit / 2}
	session.Stdout = stdout
	session.Stderr = stderr
	// Closing the client on timeout also ends Run and its output copying.
	err = session.Run("exec " + shellJoin(arguments))
	result = cr.ExecResult{
		Stdout:    stdout.buffer.String(),
		Stderr:    stderr.buffer.String(),
		Truncated: stdout.truncated || stderr.truncated,
	}
	if err == nil {
		return result, true, nil
	}
	var exitError *ssh.ExitError
	if ctx.Err() == nil && errors.As(err, &exitError) {
		result.ExitCode = exitError.ExitStatus()
		return result, true, nil
	}
	return result, true, sshContextError(ctx, err)
}
