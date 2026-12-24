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

// HydraFirewallCommand lists the rules installed by hydra-net-setup.sh. Reading
// them needs root; without it, sudo must allow exactly this iptables command.
var HydraFirewallCommand = []string{"sh", "-c",
	`if [ "$(id -u)" -eq 0 ]; then exec iptables -w -t mangle -S; else exec sudo -n iptables -w -t mangle -S; fi`}

// VerifyHydraNetwork checks that the network created by hydra-net-setup.sh
// exists on this host, isolates containers from each other, and is firewalled.
func VerifyHydraNetwork(networkName, bridgeName string) error {
	return VerifyHydraNetworkWith(runLocalDocker, func() (string, error) {
		return runRuntimeCommand(HydraFirewallCommand[0], HydraFirewallCommand[1:], runtimeCommandOptions{})
	}, networkName, bridgeName)
}

// VerifyHydraNetworkWith reads the live firewall rules, because they can be
// lost, for example in a reboot, while the Docker network stays.
func VerifyHydraNetworkWith(docker DockerRunner, firewall func() (string, error), networkName, bridgeName string) error {
	if err := verifyHydraDockerNetwork(docker, networkName, bridgeName); err != nil {
		return err
	}
	rules, err := firewall()
	if err != nil {
		return fmt.Errorf("read the firewall rules of %q (Beast needs root or passwordless sudo for \"iptables -w -t mangle -S\", see docs/Setup.md): %w: %s", networkName, err, strings.TrimSpace(rules))
	}
	if err := verifyHydraFirewall(rules, bridgeName); err != nil {
		return fmt.Errorf("Docker network %q is not firewalled; run scripts/provision/hydra-net-setup.sh on the host: %w", networkName, err)
	}
	return nil
}

// verifyHydraFirewall expects the exact rules of hydra-net-setup.sh, with the
// jump first so that no other rule can accept a packet before it.
func verifyHydraFirewall(rules, bridgeName string) error {
	chain := "BEAST-" + bridgeName
	var prerouting, hydra []string
	for _, line := range strings.Split(rules, "\n") {
		line = strings.TrimSpace(line)
		if rule, ok := strings.CutPrefix(line, "-A PREROUTING "); ok {
			prerouting = append(prerouting, rule)
		} else if rule, ok := strings.CutPrefix(line, "-A "+chain+" "); ok {
			hydra = append(hydra, rule)
		}
	}
	if len(prerouting) == 0 || prerouting[0] != "-i "+bridgeName+" -j "+chain {
		return fmt.Errorf("the jump to chain %s is not the first mangle PREROUTING rule", chain)
	}
	if len(hydra) != 2 || hydra[1] != "-j DROP" ||
		(hydra[0] != "-m conntrack --ctstate RELATED,ESTABLISHED -j RETURN" &&
			hydra[0] != "-m conntrack --ctstate ESTABLISHED,RELATED -j RETURN") {
		return fmt.Errorf("chain %s has unexpected rules %q", chain, hydra)
	}
	return nil
}

func verifyHydraDockerNetwork(docker DockerRunner, networkName, bridgeName string) error {
	output, err := docker("network", "inspect", "--format", "{{json .}}", networkName)
	if err != nil {
		return fmt.Errorf("required Docker network %q is missing or inaccessible; run scripts/provision/hydra-net-setup.sh on the host: %w: %s", networkName, err, strings.TrimSpace(output))
	}
	var network struct {
		Driver     string
		EnableIPv6 bool
		Options    map[string]string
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
	if network.EnableIPv6 {
		return fmt.Errorf("Docker network %q must not use IPv6, which its firewall rules do not cover; remove it and run scripts/provision/hydra-net-setup.sh again", networkName)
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
