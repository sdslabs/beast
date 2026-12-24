package remoteManager

import (
	"fmt"

	"github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/pkg/cr"
)

func dockerOnServer(server config.AvailableServer) cr.DockerRunner {
	return func(arguments ...string) (string, error) {
		return RunArgsOnServer(server, append([]string{"docker"}, arguments...)...)
	}
}

func VerifyHydraNetworkRemote(server config.AvailableServer, networkName, bridgeName string) error {
	if err := cr.VerifyHydraNetworkWith(dockerOnServer(server), func() (string, error) {
		return RunArgsOnServer(server, cr.HydraFirewallCommand...)
	}, networkName, bridgeName); err != nil {
		return fmt.Errorf("worker %s: %w", server.Host, err)
	}
	return nil
}

func GetSingleInternalNetworkForContainerRemote(server config.AvailableServer, containerID, hydraNetworkName string) (string, error) {
	network, err := cr.GetSingleInternalNetworkWith(dockerOnServer(server), containerID, hydraNetworkName)
	if err != nil {
		return "", fmt.Errorf("worker %s: %w", server.Host, err)
	}
	return network, nil
}
