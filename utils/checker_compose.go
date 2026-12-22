package utils

import (
	"fmt"
	"os"
	"strings"

	"github.com/sdslabs/beastv4/core"
	"gopkg.in/yaml.v2"
)

// Checker challenges give players SSH, and often sudo, on one Compose service.
// Their files get a few more options than ordinary ones, and a fixed layout: the
// "ssh" service is the only one reachable from outside, and everything else
// stays on a network without external access.

type checkerComposeService struct {
	Base     composeService `yaml:",inline"`
	Networks []string       `yaml:"networks"`
}

type checkerComposeNetwork struct {
	External bool   `yaml:"external"`
	Internal bool   `yaml:"internal"`
	Name     string `yaml:"name"`
	Driver   string `yaml:"driver"`
}

type checkerCompose struct {
	Version  string                           `yaml:"version"`
	Services map[string]checkerComposeService `yaml:"services"`
	Volumes  map[string]composeResource       `yaml:"volumes"`
	Networks map[string]checkerComposeNetwork `yaml:"networks"`
	Secrets  interface{}                      `yaml:"secrets"`
	Configs  interface{}                      `yaml:"configs"`
}

func loadCheckerCompose(composeFile string) (checkerCompose, error) {
	var compose checkerCompose
	data, err := os.ReadFile(composeFile)
	if err != nil {
		return compose, fmt.Errorf("read checker compose file: %w", err)
	}
	if err := yaml.UnmarshalStrict(data, &compose); err != nil {
		return compose, fmt.Errorf("parse checker compose file: %w", err)
	}
	return compose, nil
}

func (compose checkerCompose) baseServices() map[string]composeService {
	services := make(map[string]composeService, len(compose.Services))
	for name, service := range compose.Services {
		services[name] = service.Base
	}
	return services
}

// ValidateCheckerComposeResources is ValidateComposeResources for checker challenges.
func ValidateCheckerComposeResources(composeFile string, maxMemory, maxPids int64, maxCPUs float32) error {
	compose, err := loadCheckerCompose(composeFile)
	if err != nil {
		return err
	}
	return validateServiceResources(compose.baseServices(), maxMemory, maxPids, maxCPUs)
}

// ExtractPortsFromCheckerCompose is ExtractPortsFromCompose for checker
// challenges. It returns the single variable that publishes SSH. Unless the
// challenge allows sudo, every service must enable no-new-privileges.
func ExtractPortsFromCheckerCompose(composeFile string, allowSudo bool) ([]string, error) {
	compose, err := loadCheckerCompose(composeFile)
	if err != nil {
		return nil, err
	}
	services := compose.baseServices()
	// Networks are checked separately below, everything else by the shared rules.
	common := Compose{Services: services, Volumes: compose.Volumes, Secrets: compose.Secrets, Configs: compose.Configs}
	if err := validateComposeSecurity(composeFile, common, composePolicy{
		capabilities:         InstanceCapabilities,
		allowPrivilegeGrants: allowSudo,
	}); err != nil {
		return nil, err
	}
	if err := validateCheckerNetworks(compose); err != nil {
		return nil, err
	}
	if err := validateCheckerPorts(services); err != nil {
		return nil, err
	}
	return composePortVariables(services)
}

func validateCheckerNetworks(compose checkerCompose) error {
	var hydra, internal string
	for key, network := range compose.Networks {
		if network.External {
			name := network.Name
			if name == "" {
				name = key
			}
			if name != core.HYDRA_NETWORK_NAME {
				return fmt.Errorf("external network %q is not allowed; only %q is", name, core.HYDRA_NETWORK_NAME)
			}
			if hydra != "" {
				return fmt.Errorf("network %q is declared more than once", core.HYDRA_NETWORK_NAME)
			}
			hydra = key
			continue
		}
		if !network.Internal {
			return fmt.Errorf("network %q must set internal: true", key)
		}
		// A fixed name would put every player's instance on the same network.
		if network.Name != "" {
			return fmt.Errorf("internal network %q cannot set a name", key)
		}
		if network.Driver != "" && network.Driver != "bridge" {
			return fmt.Errorf("network %q uses forbidden driver %q", key, network.Driver)
		}
		if internal != "" {
			return fmt.Errorf("compose file must define exactly one internal network")
		}
		internal = key
	}
	if hydra == "" {
		return fmt.Errorf("compose file must define the external network %q", core.HYDRA_NETWORK_NAME)
	}
	if internal == "" {
		return fmt.Errorf("compose file must define exactly one internal network")
	}

	if _, ok := compose.Services[core.SSH_CONTAINER_COMPOSE]; !ok {
		return fmt.Errorf("compose file must define the service %q", core.SSH_CONTAINER_COMPOSE)
	}
	for name, service := range compose.Services {
		if service.Base.NetworkMode != "" {
			return fmt.Errorf("service %q cannot set network_mode", name)
		}
		// Without networks, Compose attaches a service to the default network,
		// which can reach the outside.
		if !StringInSlice(internal, service.Networks) {
			return fmt.Errorf("service %q must join the internal network %q", name, internal)
		}
		onHydra := StringInSlice(hydra, service.Networks)
		if name == core.SSH_CONTAINER_COMPOSE && !onHydra {
			return fmt.Errorf("service %q must join the network %q", name, core.HYDRA_NETWORK_NAME)
		}
		if name != core.SSH_CONTAINER_COMPOSE && onHydra {
			return fmt.Errorf("service %q cannot join the network %q; only %q can", name, core.HYDRA_NETWORK_NAME, core.SSH_CONTAINER_COMPOSE)
		}
		for _, network := range service.Networks {
			if network != internal && network != hydra {
				return fmt.Errorf("service %q joins unknown network %q", name, network)
			}
		}
	}
	return nil
}

func validateCheckerPorts(services map[string]composeService) error {
	for name, service := range services {
		if name != core.SSH_CONTAINER_COMPOSE && len(service.Ports) > 0 {
			return fmt.Errorf("service %q cannot publish ports; only %q can", name, core.SSH_CONTAINER_COMPOSE)
		}
	}
	ports := services[core.SSH_CONTAINER_COMPOSE].Ports
	if len(ports) != 1 {
		return fmt.Errorf("service %q must publish exactly one port", core.SSH_CONTAINER_COMPOSE)
	}
	match := portRegex.FindStringSubmatch(ports[0])
	if match == nil || match[2] != fmt.Sprint(core.SSH_PORT) || strings.HasSuffix(ports[0], "/udp") {
		return fmt.Errorf("service %q must publish ${VARIABLE}:%d, got %q", core.SSH_CONTAINER_COMPOSE, core.SSH_PORT, ports[0])
	}
	return nil
}
