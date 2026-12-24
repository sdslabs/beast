package utils

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/docker/go-units"
	"gopkg.in/yaml.v2"
)

type composeService struct {
	Build             interface{}   `yaml:"build"`
	Image             string        `yaml:"image"`
	Command           interface{}   `yaml:"command"`
	Entrypoint        interface{}   `yaml:"entrypoint"`
	Environment       interface{}   `yaml:"environment"`
	DependsOn         interface{}   `yaml:"depends_on"`
	Healthcheck       interface{}   `yaml:"healthcheck"`
	ReadOnly          bool          `yaml:"read_only"`
	Restart           string        `yaml:"restart"`
	Ports             []string      `yaml:"ports"`
	Privileged        bool          `yaml:"privileged"`
	NetworkMode       string        `yaml:"network_mode"`
	PID               string        `yaml:"pid"`
	IPC               string        `yaml:"ipc"`
	UTS               string        `yaml:"uts"`
	UserNSMode        string        `yaml:"userns_mode"`
	Runtime           string        `yaml:"runtime"`
	CgroupParent      string        `yaml:"cgroup_parent"`
	ContainerName     string        `yaml:"container_name"`
	Volumes           []interface{} `yaml:"volumes"`
	Devices           []string      `yaml:"devices"`
	CapAdd            []string      `yaml:"cap_add"`
	CapDrop           []string      `yaml:"cap_drop"`
	SecurityOpt       []string      `yaml:"security_opt"`
	DeviceCgroupRules []string      `yaml:"device_cgroup_rules"`
	Sysctls           interface{}   `yaml:"sysctls"`
	Secrets           interface{}   `yaml:"secrets"`
	Configs           interface{}   `yaml:"configs"`
	EnvFile           interface{}   `yaml:"env_file"`
	Extends           interface{}   `yaml:"extends"`
	CredentialSpec    interface{}   `yaml:"credential_spec"`
	VolumesFrom       []string      `yaml:"volumes_from"`
	Links             []string      `yaml:"links"`
	ExternalLinks     []string      `yaml:"external_links"`
	MemoryLimit       interface{}   `yaml:"mem_limit"`
	CPUsLimit         interface{}   `yaml:"cpus"`
	PidsLimit         int64         `yaml:"pids_limit"`
}

func ValidateComposeResources(composeFile string, maxMemory, maxPids int64, maxCPUs float32) error {
	data, err := os.ReadFile(composeFile)
	if err != nil {
		return err
	}
	var compose Compose
	if err := yaml.UnmarshalStrict(data, &compose); err != nil {
		return err
	}
	return validateServiceResources(compose.Services, maxMemory, maxPids, maxCPUs)
}

func validateServiceResources(services map[string]composeService, maxMemory, maxPids int64, maxCPUs float32) error {
	var totalMemory, totalPids int64
	var totalCPUs float64
	for name, service := range services {
		memory, err := parseComposeMemory(service.MemoryLimit)
		if err != nil || memory <= 0 {
			return fmt.Errorf("service %q must set a valid positive mem_limit", name)
		}
		cpus, err := strconv.ParseFloat(fmt.Sprint(service.CPUsLimit), 64)
		if err != nil || cpus <= 0 || math.IsInf(cpus, 0) || math.IsNaN(cpus) {
			return fmt.Errorf("service %q must set a valid positive cpus limit", name)
		}
		if service.PidsLimit <= 0 {
			return fmt.Errorf("service %q must set a positive pids_limit", name)
		}
		if memory > maxMemory-totalMemory || service.PidsLimit > maxPids-totalPids || cpus > float64(maxCPUs)-totalCPUs+1e-9 {
			return fmt.Errorf("Compose services exceed challenge resource limits")
		}
		totalMemory += memory
		totalPids += service.PidsLimit
		totalCPUs += cpus
	}
	return nil
}

func parseComposeMemory(value interface{}) (int64, error) {
	switch typed := value.(type) {
	case int:
		return int64(typed), nil
	case int64:
		return typed, nil
	case uint64:
		if typed > math.MaxInt64 {
			return 0, fmt.Errorf("memory limit overflows int64")
		}
		return int64(typed), nil
	case string:
		return units.RAMInBytes(typed)
	default:
		return 0, fmt.Errorf("unsupported memory limit %v", value)
	}
}

type composeResource struct {
	External interface{} `yaml:"external"`
}

type Compose struct {
	Version  string                     `yaml:"version"`
	Services map[string]composeService  `yaml:"services"`
	Volumes  map[string]composeResource `yaml:"volumes"`
	Networks map[string]composeResource `yaml:"networks"`
	Secrets  interface{}                `yaml:"secrets"`
	Configs  interface{}                `yaml:"configs"`
}

var portRegex = regexp.MustCompile(`^\$\{([A-Z_][A-Z0-9_]*)\}:([1-9][0-9]{0,4})(/(tcp|udp))?$`)

func composeResourceIsExternal(value interface{}) bool {
	switch external := value.(type) {
	case nil:
		return false
	case bool:
		return external
	default:
		return true
	}
}

func validateComposeVolume(composeDir string, value interface{}) error {
	if volume, ok := value.(string); ok {
		parts := strings.Split(volume, ":")
		if len(parts) == 1 {
			return nil
		}
		source := parts[0]
		if source == "" || strings.Contains(source, "${") {
			return fmt.Errorf("volume source %q cannot be validated", source)
		}
		if !strings.Contains(source, "/") && !strings.HasPrefix(source, ".") && !strings.HasPrefix(source, "~") {
			return nil
		}
		if filepath.IsAbs(source) || strings.HasPrefix(source, "~") {
			return fmt.Errorf("host volume source is not allowed: %s", source)
		}
		readOnly := false
		for _, option := range parts[2:] {
			if option == "ro" || option == "readonly" {
				readOnly = true
			}
		}
		if !readOnly {
			return fmt.Errorf("project bind mount %q must be read-only", source)
		}
		if _, err := ResolvePathWithin(composeDir, source); err != nil {
			return fmt.Errorf("invalid project volume source %q: %w", source, err)
		}
		return nil
	}

	encoded, err := yaml.Marshal(value)
	if err != nil {
		return fmt.Errorf("parse volume definition: %w", err)
	}
	var volume struct {
		Type     string `yaml:"type"`
		Source   string `yaml:"source"`
		ReadOnly bool   `yaml:"read_only"`
	}
	if err := yaml.Unmarshal(encoded, &volume); err != nil {
		return fmt.Errorf("parse volume definition: %w", err)
	}
	if volume.Type == "volume" || (volume.Type == "" && volume.Source != "") {
		return nil
	}
	if volume.Type != "bind" {
		return fmt.Errorf("unsupported volume type %q", volume.Type)
	}
	if !volume.ReadOnly {
		return fmt.Errorf("project bind mount %q must be read-only", volume.Source)
	}
	if filepath.IsAbs(volume.Source) || strings.HasPrefix(volume.Source, "~") {
		return fmt.Errorf("host volume source is not allowed: %s", volume.Source)
	}
	if _, err := ResolvePathWithin(composeDir, volume.Source); err != nil {
		return fmt.Errorf("invalid project volume source %q: %w", volume.Source, err)
	}
	return nil
}

func validateComposeBuild(composeDir string, value interface{}) error {
	if value == nil {
		return nil
	}
	if contextPath, ok := value.(string); ok {
		if _, err := ResolvePathWithin(composeDir, contextPath); err != nil {
			return fmt.Errorf("invalid build context %q: %w", contextPath, err)
		}
		return nil
	}

	encoded, err := yaml.Marshal(value)
	if err != nil {
		return fmt.Errorf("parse build definition: %w", err)
	}
	var build struct {
		Context            string      `yaml:"context"`
		Dockerfile         string      `yaml:"dockerfile"`
		AdditionalContexts interface{} `yaml:"additional_contexts"`
		Secrets            interface{} `yaml:"secrets"`
		SSH                interface{} `yaml:"ssh"`
	}
	if err := yaml.Unmarshal(encoded, &build); err != nil {
		return fmt.Errorf("parse build definition: %w", err)
	}
	if build.AdditionalContexts != nil || build.Secrets != nil || build.SSH != nil {
		return fmt.Errorf("build additional_contexts, secrets, and ssh are not allowed")
	}
	if build.Context == "" {
		build.Context = "."
	}
	if _, err := ResolvePathWithin(composeDir, build.Context); err != nil {
		return fmt.Errorf("invalid build context %q: %w", build.Context, err)
	}
	if build.Dockerfile != "" {
		dockerfilePath := filepath.Join(build.Context, build.Dockerfile)
		if _, err := ResolvePathWithin(composeDir, dockerfilePath); err != nil {
			return fmt.Errorf("invalid build dockerfile %q: %w", build.Dockerfile, err)
		}
	}
	return nil
}

func validateComposeEnvFiles(composeDir string, value interface{}) error {
	if value == nil {
		return nil
	}
	values, ok := value.([]interface{})
	if !ok {
		values = []interface{}{value}
	}
	for _, item := range values {
		path, ok := item.(string)
		if !ok {
			encoded, err := yaml.Marshal(item)
			if err != nil {
				return fmt.Errorf("parse env_file: %w", err)
			}
			var entry struct {
				Path string `yaml:"path"`
			}
			if err := yaml.Unmarshal(encoded, &entry); err != nil {
				return fmt.Errorf("parse env_file: %w", err)
			}
			path = entry.Path
		}
		if _, err := ResolvePathWithin(composeDir, path); err != nil {
			return fmt.Errorf("invalid env_file %q: %w", path, err)
		}
	}
	return nil
}

// composePolicy holds the only rules that differ between ordinary and checker challenges.
type composePolicy struct {
	capabilities         []string
	allowPrivilegeGrants bool // Skips the no-new-privileges requirement, which breaks sudo.
}

var defaultComposePolicy = composePolicy{
	capabilities: []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID"},
}

func validateComposeSecurity(composeFile string, compose Compose, policy composePolicy) error {
	if compose.Secrets != nil || compose.Configs != nil {
		return fmt.Errorf("top-level secrets and configs are not allowed")
	}
	for name, resource := range compose.Volumes {
		if composeResourceIsExternal(resource.External) {
			return fmt.Errorf("external volume %q is not allowed", name)
		}
	}
	for name, resource := range compose.Networks {
		if composeResourceIsExternal(resource.External) {
			return fmt.Errorf("external network %q is not allowed", name)
		}
	}

	composeDir := filepath.Dir(composeFile)
	for name, service := range compose.Services {
		if service.Privileged {
			return fmt.Errorf("service %q cannot be privileged", name)
		}
		if service.Restart != "" && service.Restart != "no" {
			return fmt.Errorf("service %q cannot set restart policy %q", name, service.Restart)
		}
		withoutPorts := service
		withoutPorts.Ports = nil
		encodedService, err := yaml.Marshal(withoutPorts)
		if err != nil {
			return fmt.Errorf("inspect service %q interpolation: %w", name, err)
		}
		if strings.Contains(string(encodedService), "${") {
			return fmt.Errorf("service %q can use variable interpolation only for managed ports", name)
		}
		if service.NetworkMode != "" && service.NetworkMode != "bridge" && service.NetworkMode != "none" {
			return fmt.Errorf("service %q uses forbidden network_mode %q", name, service.NetworkMode)
		}
		if service.PID != "" || service.IPC != "" || service.UTS != "" || service.UserNSMode != "" {
			return fmt.Errorf("service %q requests a host namespace", name)
		}
		if service.Runtime != "" || service.CgroupParent != "" || service.ContainerName != "" {
			return fmt.Errorf("service %q overrides host-managed container settings", name)
		}
		if len(service.Devices) > 0 || len(service.DeviceCgroupRules) > 0 || service.Sysctls != nil {
			return fmt.Errorf("service %q requests additional host privileges", name)
		}
		for _, capability := range service.CapAdd {
			if !StringInSlice(strings.ToUpper(capability), policy.capabilities) {
				return fmt.Errorf("service %q requests forbidden capability %q", name, capability)
			}
		}
		dropsAllCapabilities := false
		for _, capability := range service.CapDrop {
			if strings.EqualFold(capability, "ALL") {
				dropsAllCapabilities = true
			}
		}
		if !dropsAllCapabilities {
			return fmt.Errorf("service %q must set cap_drop to ALL", name)
		}
		if service.Secrets != nil || service.Configs != nil {
			return fmt.Errorf("service %q uses unsupported secrets or configs", name)
		}
		if service.Extends != nil || service.CredentialSpec != nil || len(service.VolumesFrom) > 0 || len(service.Links) > 0 || len(service.ExternalLinks) > 0 {
			return fmt.Errorf("service %q references host-managed services or credentials", name)
		}
		if err := validateComposeBuild(composeDir, service.Build); err != nil {
			return fmt.Errorf("service %q: %w", name, err)
		}
		if err := validateComposeEnvFiles(composeDir, service.EnvFile); err != nil {
			return fmt.Errorf("service %q: %w", name, err)
		}
		noNewPrivileges := false
		for _, option := range service.SecurityOpt {
			if option == "no-new-privileges:true" {
				noNewPrivileges = true
			} else {
				return fmt.Errorf("service %q uses forbidden security_opt %q", name, option)
			}
		}
		if !noNewPrivileges && !policy.allowPrivilegeGrants {
			return fmt.Errorf("service %q must enable no-new-privileges", name)
		}
		for _, volume := range service.Volumes {
			if err := validateComposeVolume(composeDir, volume); err != nil {
				return fmt.Errorf("service %q: %w", name, err)
			}
		}
	}
	return nil
}

func ExtractPortsFromCompose(composeFile string) ([]string, error) {
	data, err := os.ReadFile(composeFile)
	if err != nil {
		return nil, fmt.Errorf("error while reading compose file: %w", err)
	}
	var raw Compose
	err = yaml.UnmarshalStrict(data, &raw)
	if err != nil {
		return nil, fmt.Errorf("error while parsing compose file: %s", err.Error())
	}
	if err := validateComposeSecurity(composeFile, raw, defaultComposePolicy); err != nil {
		return nil, err
	}
	return composePortVariables(raw.Services)
}

func composePortVariables(services map[string]composeService) ([]string, error) {
	portVariables := make([]string, 0)
	seen := make(map[string]bool)
	for _, service := range services {
		for _, port := range service.Ports {
			match := portRegex.FindStringSubmatch(port)
			if match == nil {
				return nil, fmt.Errorf("invalid port %q: expected ${VARIABLE}:containerPort", port)
			}
			if _, err := strconv.ParseUint(match[2], 10, 16); err != nil {
				return nil, fmt.Errorf("invalid container port %q", match[2])
			}
			if seen[match[1]] {
				return nil, fmt.Errorf("duplicate port variable %q", match[1])
			}
			seen[match[1]] = true
			portVariables = append(portVariables, match[1])
		}
	}

	sort.Strings(portVariables)
	return portVariables, nil
}
