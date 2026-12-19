package cr

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// DockerRunner runs the docker CLI with the given arguments, locally or on a
// worker, so that both share one implementation of the checks below.
type DockerRunner func(arguments ...string) (string, error)

func runLocalDocker(arguments ...string) (string, error) {
	return runRuntimeCommand("docker", arguments, runtimeCommandOptions{})
}

// VerifyHydraNetwork checks that the network created by hydra-net-setup.sh
// exists on this host and isolates containers from each other.
func VerifyHydraNetwork(networkName, bridgeName string) error {
	return VerifyHydraNetworkWith(runLocalDocker, networkName, bridgeName)
}

func VerifyHydraNetworkWith(docker DockerRunner, networkName, bridgeName string) error {
	output, err := docker("network", "inspect", "--format", "{{json .}}", networkName)
	if err != nil {
		return fmt.Errorf("required Docker network %q is missing or inaccessible; run scripts/provision/hydra-net-setup.sh on the host: %w: %s", networkName, err, strings.TrimSpace(output))
	}
	var network struct {
		Driver  string
		Options map[string]string
	}
	if err := json.Unmarshal([]byte(output), &network); err != nil {
		return fmt.Errorf("inspect Docker network %q: %w", networkName, err)
	}
	if network.Driver != "bridge" {
		return fmt.Errorf("Docker network %q must use bridge driver, got %q", networkName, network.Driver)
	}
	if got := network.Options["com.docker.network.bridge.name"]; got != bridgeName {
		return fmt.Errorf("Docker network %q must use bridge interface %q, got %q", networkName, bridgeName, got)
	}
	if network.Options["com.docker.network.bridge.enable_icc"] != "false" {
		return fmt.Errorf("Docker network %q must block traffic between containers (enable_icc=false); remove it and run scripts/provision/hydra-net-setup.sh again", networkName)
	}
	return nil
}

// GetSingleInternalNetworkForContainer returns the one internal network a
// Compose instance's checker should join to reach its services.
func GetSingleInternalNetworkForContainer(containerID, hydraNetworkName string) (string, error) {
	return GetSingleInternalNetworkWith(runLocalDocker, containerID, hydraNetworkName)
}

func GetSingleInternalNetworkWith(docker DockerRunner, containerID, hydraNetworkName string) (string, error) {
	output, err := docker("container", "inspect", "--format", "{{json .NetworkSettings.Networks}}", containerID)
	if err != nil {
		return "", fmt.Errorf("inspect container %s: %w: %s", containerID, err, strings.TrimSpace(output))
	}
	var networks map[string]json.RawMessage
	if err := json.Unmarshal([]byte(output), &networks); err != nil {
		return "", fmt.Errorf("inspect networks of container %s: %w", containerID, err)
	}

	internal := make([]string, 0, 1)
	for name := range networks {
		if name == hydraNetworkName {
			continue
		}
		output, err := docker("network", "inspect", "--format", "{{.Internal}}", name)
		if err != nil {
			return "", fmt.Errorf("inspect network %q of container %s: %w: %s", name, containerID, err, strings.TrimSpace(output))
		}
		if strings.TrimSpace(output) == "true" {
			internal = append(internal, name)
		}
	}
	if len(internal) != 1 {
		sort.Strings(internal)
		return "", fmt.Errorf("container %s must be attached to exactly one internal checker network, got %v", containerID, internal)
	}
	return internal[0], nil
}
