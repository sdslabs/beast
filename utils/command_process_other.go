//go:build !unix

package utils

import "os/exec"

// CommandContext kills the direct child; WaitDelay still bounds inherited pipes.
func configureCommandProcess(command *exec.Cmd) {}
