package cr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// PlayerSSHTimeout bounds adding the player's key and starting sshd.
const PlayerSSHTimeout = 30 * time.Second

// The key arrives as $1 so that it is never parsed as shell code.
const playerSSHScript = `set -e
umask 077
mkdir -p /home/beast/.ssh
keys=/home/beast/.ssh/authorized_keys
if [ -s "$keys" ] && [ -n "$(tail -c 1 "$keys")" ]; then echo >> "$keys"; fi
printf '%s\n' "$1" >> "$keys"
chmod 700 /home/beast/.ssh
chmod 600 "$keys"
chown -R beast:beast-grp /home/beast/.ssh
service ssh start
`

// PlayerSSHCommand returns the in-container command that authorizes publicKey
// for the beast user and starts sshd.
func PlayerSSHCommand(publicKey string) ([]string, error) {
	publicKey = strings.TrimSpace(publicKey)
	if publicKey == "" {
		return nil, errors.New("player SSH public key is empty")
	}
	if strings.ContainsAny(publicKey, "\r\n\x00") {
		return nil, errors.New("player SSH public key must be a single line")
	}
	return []string{"sh", "-c", playerSSHScript, "sh", publicKey}, nil
}

// PlayerSSHError turns the result of PlayerSSHCommand into an error.
func PlayerSSHError(containerID string, result ExecResult) error {
	if result.ExitCode == 0 {
		return nil
	}
	return fmt.Errorf("set up player SSH in container %s: exit code %d: %s", containerID, result.ExitCode,
		strings.TrimSpace(result.Stdout+"\n"+result.Stderr))
}

// StartPlayerSSH starts sshd in an instance and authorizes the player's key.
func StartPlayerSSH(containerID, publicKey string) error {
	command, err := PlayerSSHCommand(publicKey)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), PlayerSSHTimeout)
	defer cancel()
	result, err := ExecContainer(ctx, containerID, command, 0)
	if err != nil {
		return fmt.Errorf("set up player SSH in container %s: %w", containerID, err)
	}
	return PlayerSSHError(containerID, result)
}

// ComposeServiceContainer returns the container of one service in a Compose project.
func ComposeServiceContainer(projectName, service string) (string, error) {
	return ComposeServiceContainerWith(runLocalDocker, projectName, service)
}

// ComposeServiceContainerWith looks the container up by its Compose labels:
// "docker compose ps" can mix warnings into the IDs.
func ComposeServiceContainerWith(docker DockerRunner, projectName, service string) (string, error) {
	if projectName == "" || service == "" {
		return "", errors.New("Compose project and service names are required")
	}
	output, err := docker("ps", "--quiet", "--no-trunc",
		"--filter", "label=com.docker.compose.project="+projectName,
		"--filter", "label=com.docker.compose.service="+service)
	if err != nil {
		return "", fmt.Errorf("find service %q of Compose project %s: %w: %s", service, projectName, err, strings.TrimSpace(output))
	}
	ids := strings.Fields(output)
	if len(ids) != 1 {
		return "", fmt.Errorf("Compose project %s must have exactly one running %q container, got %d", projectName, service, len(ids))
	}
	if len(ids[0]) < 12 {
		return "", fmt.Errorf("docker returned invalid container ID %q", ids[0])
	}
	return ids[0][:12], nil
}
