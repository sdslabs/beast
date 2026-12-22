package remoteManager

import (
	"context"
	"fmt"

	"github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/pkg/cr"
)

func StartPlayerSSHRemote(server config.AvailableServer, containerID, publicKey string) error {
	command, err := cr.PlayerSSHCommand(publicKey)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), cr.PlayerSSHTimeout)
	defer cancel()
	result, err := ExecContainerRemote(ctx, server, containerID, command, 0)
	if err == nil {
		err = cr.PlayerSSHError(containerID, result)
	}
	if err != nil {
		return fmt.Errorf("worker %s: %w", server.Host, err)
	}
	return nil
}

func ComposeServiceContainerRemote(server config.AvailableServer, projectName, service string) (string, error) {
	id, err := cr.ComposeServiceContainerWith(dockerOnServer(server), projectName, service)
	if err != nil {
		return "", fmt.Errorf("worker %s: %w", server.Host, err)
	}
	return id, nil
}
