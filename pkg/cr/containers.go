package cr

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/errdefs"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/pkg/defaults"
	utils "github.com/sdslabs/beastv4/utils"

	log "github.com/sirupsen/logrus"
	"golang.org/x/net/context"
)

type PortMapping struct {
	HostPort      uint32
	ContainerPort uint32
}

type ExecResult struct {
	ExitCode int
	Output   string
}

// TrafficType is the protocol supported by container ingress and egress through
// the port mappings.
type TrafficType string

// String returns the string representation of the traffic type.
func (t TrafficType) String() string {
	return string(t)
}

const (
	TCPTraffic TrafficType = "tcp"
	UDPTraffic TrafficType = "udp"

	DefaultTraffic TrafficType = TCPTraffic
)

func IsValidTrafficType(t string) bool {
	switch TrafficType(t) {
	case TCPTraffic, UDPTraffic:
		return true
	default:
		return false
	}
}

func GetValidTrafficTypes() []string {
	return []string{UDPTraffic.String(), TCPTraffic.String()}
}

type CreateContainerConfig struct {
	PortMapping      []PortMapping
	MountsMap        map[string]string
	ImageId          string
	ContainerName    string
	ChallengeName    string
	ContainerEnv     []string
	ContainerNetwork string
	Traffic          TrafficType
	Labels           map[string]string

	CPUShares int64
	CPUsLimit float32
	Memory    int64
	PidsLimit int64
}

func (c *CreateContainerConfig) TrafficType() string {
	if c.Traffic.String() == "" {
		return DefaultTraffic.String()
	}

	return c.Traffic.String()
}

type Log struct {
	Stderr string
	Stdout string
}

// Function is equivalent to docker ps -a
func SearchContainerByFilter(filterMap map[string]string) ([]types.Container, error) {
	cli, err := newDockerClient()
	if err != nil {
		return []types.Container{}, err
	}

	filterArgs := filters.NewArgs()
	for key, val := range filterMap {
		filterArgs.Add(key, val)
	}

	containers, err := cli.ContainerList(context.Background(), types.ContainerListOptions{
		All:     true,
		Filters: filterArgs,
	})

	return containers, err
}

// Function is equivalent to docker ps
func SearchRunningContainerByFilter(filterMap map[string]string) ([]types.Container, error) {
	cli, err := newDockerClient()
	if err != nil {
		return []types.Container{}, err
	}

	filterArgs := filters.NewArgs()
	for key, val := range filterMap {
		filterArgs.Add(key, val)
	}

	containers, err := cli.ContainerList(context.Background(), types.ContainerListOptions{
		Filters: filterArgs,
	})

	return containers, err
}

func StopAndRemoveContainer(containerId string) error {
	cli, err := newDockerClient()
	if err != nil {
		return err
	}

	// Try to stop using default timeout we are using for beast
	err = cli.ContainerStop(context.Background(), containerId, &defaults.DefaultDockerStopTimeout)
	if errdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	log.Debug("Stopped container with ID ", containerId)

	log.Debug("Removing container with ID ", containerId)
	err = cli.ContainerRemove(context.Background(), containerId, types.ContainerRemoveOptions{
		RemoveVolumes: false,
		RemoveLinks:   false,
		Force:         true,
	})
	if errdefs.IsNotFound(err) {
		return nil
	}

	return err
}

func CreateContainerFromImage(containerConfig *CreateContainerConfig) (string, error) {
	containerName := containerConfig.ContainerName
	ctx := context.Background()
	cli, err := newDockerClient()
	if err != nil {
		return "", err
	}

	portSet := make(nat.PortSet)
	portMap := make(nat.PortMap)

	for _, portMapping := range containerConfig.PortMapping {
		natPort, err := nat.NewPort(containerConfig.TrafficType(), strconv.Itoa(int(portMapping.ContainerPort)))
		if err != nil {
			return "", fmt.Errorf("error while creating new port from port %d", portMapping.ContainerPort)
		}

		portSet[natPort] = struct{}{}

		portMap[natPort] = []nat.PortBinding{{
			HostIP:   "0.0.0.0",
			HostPort: strconv.Itoa(int(portMapping.HostPort)),
		}}
	}

	labels := map[string]string{
		"beast.challenge":             containerConfig.ChallengeName,
		"com.sdslabs.beast.project":   utils.ProjectNameNotInstanced(containerConfig.ChallengeName),
		"com.docker.compose.project":  utils.ProjectNameNotInstanced(containerConfig.ChallengeName),
		"com.sdslabs.beast.challenge": containerConfig.ChallengeName,
	}
	for k, v := range containerConfig.Labels {
		labels[k] = v
	}

	config := &container.Config{
		Image:        containerConfig.ImageId,
		ExposedPorts: portSet,
		Env:          containerConfig.ContainerEnv,
		Labels:       labels,
	}

	var mountBindings []mount.Mount
	for src, dest := range containerConfig.MountsMap {
		mnt := mount.Mount{
			Type:   mount.TypeBind,
			Source: src,
			Target: dest,
		}

		mountBindings = append(mountBindings, mnt)
	}

	resources := container.Resources{
		NanoCPUs:  int64(containerConfig.CPUsLimit * 1e9),
		CPUShares: containerConfig.CPUShares,
		Memory:    containerConfig.Memory,
		PidsLimit: &containerConfig.PidsLimit,
	}

	hostConfig := &container.HostConfig{
		PortBindings: portMap,
		Mounts:       mountBindings,
		NetworkMode:  container.NetworkMode(containerConfig.ContainerNetwork),
		Resources:    resources,
	}

	createResp, err := cli.ContainerCreate(ctx, config, hostConfig, nil, nil, containerName)
	if err != nil && len(containerConfig.MountsMap) > 0 && strings.Contains(err.Error(), "bind source path does not exist") {
		if binds, ok := verifiedHostBinds(containerConfig.MountsMap); ok {
			hostConfig.Mounts = nil
			hostConfig.Binds = binds
			createResp, err = cli.ContainerCreate(ctx, config, hostConfig, nil, nil, containerName)
		}
	}
	if err != nil {
		log.Errorf("Error while creating the container with name %s", containerName)
		return "", err
	}

	containerId := createResp.ID
	if len(createResp.Warnings) > 0 {
		log.Warnf("Warnings while creating the container : %s", createResp.Warnings)
	}

	if err := cli.ContainerStart(ctx, containerId, types.ContainerStartOptions{}); err != nil {
		if cleanupErr := cli.ContainerRemove(ctx, containerId, types.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); cleanupErr != nil {
			log.Warnf("Unable to remove container %s after startup failure: %v", containerId, cleanupErr)
		}
		return "", err
	}

	return containerId, nil
}

func verifiedHostBinds(mountsMap map[string]string) ([]string, bool) {
	if len(mountsMap) == 0 {
		return nil, false
	}
	binds := make([]string, 0, len(mountsMap))
	for src, dest := range mountsMap {
		if src == "" || dest == "" || strings.Contains(src, ":") || strings.Contains(dest, ":") {
			return nil, false
		}
		if _, err := os.Stat(src); err != nil {
			return nil, false
		}
		binds = append(binds, fmt.Sprintf("%s:%s", src, dest))
	}
	return binds, true
}

func GetContainerStdLogs(containerID string) (*Log, error) {
	var stdout, stderr bytes.Buffer
	if err := writeContainerLogs(containerID, false, &stdout, &stderr); err != nil {
		return nil, err
	}
	return &Log{Stdout: stdout.String(), Stderr: stderr.String()}, nil
}

func ShowLiveContainerLogs(containerID string) error {
	return writeContainerLogs(containerID, true, os.Stdout, os.Stderr)
}

func writeContainerLogs(containerID string, follow bool, stdout, stderr io.Writer) error {
	ctx := context.Background()
	cli, err := newDockerClient()
	if err != nil {
		return err
	}
	defer cli.Close()

	info, err := cli.ContainerInspect(ctx, containerID)
	if err != nil {
		return err
	}
	stream, err := cli.ContainerLogs(ctx, containerID, types.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Details:    true,
		Follow:     follow,
	})
	if err != nil {
		return err
	}
	defer stream.Close()

	if info.Config != nil && info.Config.Tty {
		_, err = io.Copy(stdout, stream)
	} else {
		_, err = stdcopy.StdCopy(stdout, stderr, stream)
	}
	return err
}

func CommitContainer(containerId string) (string, error) {
	ctx := context.Background()
	cli, err := newDockerClient()
	if err != nil {
		return "", err
	}

	commitResp, err := cli.ContainerCommit(ctx, containerId, types.ContainerCommitOptions{})
	if err != nil {
		return "", err
	}

	return NormalizeImageID(commitResp.ID)
}

func RunCommandInContainer(containerID string, cmd []string) (ExecResult, error) {
	result := ExecResult{
		ExitCode: 1,
	}

	cli, err := newDockerClient()
	if err != nil {
		return result, err
	}

	ctx := context.Background()

	execResp, err := cli.ContainerExecCreate(
		ctx,
		containerID,
		types.ExecConfig{
			Cmd:          cmd,
			Tty:          true,
			AttachStdout: true,
			AttachStderr: true,
		},
	)
	if err != nil {
		return result, err
	}

	resp, err := cli.ContainerExecAttach(
		ctx,
		execResp.ID,
		types.ExecStartCheck{},
	)
	if err != nil {
		return result, err
	}
	defer resp.Close()

	var output bytes.Buffer
	_, err = io.Copy(&output, resp.Reader)
	if err != nil {
		return result, err
	}

	result.Output = output.String()

	inspect, err := cli.ContainerExecInspect(ctx, execResp.ID)
	if err != nil {
		return result, err
	}

	result.ExitCode = inspect.ExitCode
	return result, nil
}

// HasExposedPort checks via the Docker SDK whether the container has the specified port
// published/configured in NetworkSettings.Ports or Config.ExposedPorts.
func HasExposedPort(containerID string, port uint32, traffic TrafficType) (bool, error) {
	cli, err := newDockerClient()
	if err != nil {
		return false, err
	}
	inspect, err := cli.ContainerInspect(context.Background(), containerID)
	if err != nil {
		return false, err
	}
	proto := traffic.String()
	if proto == "" {
		proto = DefaultTraffic.String()
	}
	key := nat.Port(fmt.Sprintf("%d/%s", port, proto))
	if inspect.NetworkSettings != nil {
		if bindings, ok := inspect.NetworkSettings.Ports[key]; ok && len(bindings) > 0 {
			return true, nil
		}
	}
	if inspect.Config != nil {
		if _, ok := inspect.Config.ExposedPorts[key]; ok {
			return true, nil
		}
	}
	return false, nil
}

// VerifyComposeProjectRunning verifies all services in a docker compose project are running.
func VerifyComposeProjectRunning(projectName string) error {
	return validateAllComposeServicesRunning(projectName, projectName)
}

func DeployContainerFromCompose(challengeName string, projectName string, stagedPath string, composeFileName string, ports map[string]uint32) (string, error) {
	extractDir := filepath.Join(stagedPath, challengeName)
	composeFile := filepath.Join(extractDir, composeFileName)

	log.Debugf("Deploying challenge %s using docker compose with project name %s and file %s", challengeName, projectName, composeFileName)

	// Deploy with project name - Docker Compose automatically labels containers with
	// com.docker.compose.project=<projectName>
	upCmd := newDockerCmd("compose",
		"-f", composeFile,
		"-p", projectName,
		"up", "-d")

	extraEnv := make([]string, 0, len(ports))
	for variable, port := range ports {
		extraEnv = append(extraEnv, fmt.Sprintf("%s=%s", variable, strconv.FormatUint(uint64(port), 10)))
	}

	upCmd.Env = dockerCommandEnv(extraEnv...)

	var upOutput bytes.Buffer
	upCmd.Stdout = &upOutput
	upCmd.Stderr = &upOutput

	if err := upCmd.Run(); err != nil {
		log.Errorf("docker compose up failed for challenge %s. Output:\n%s", challengeName, upOutput.String())
		return "", fmt.Errorf("error while running docker compose up: %v", err)
	}

	if err := validateAllComposeServicesRunning(projectName, challengeName); err != nil {
		return "", err
	}

	primaryContainerId, err := getPrimaryComposeContainerId(projectName)
	if err != nil {
		return "", fmt.Errorf("get primary container for %s: %w", challengeName, err)
	}

	log.Printf("container Id: %s", primaryContainerId)

	log.Debugf("Verified challenge %s services are running. Primary container: %s", challengeName, primaryContainerId)
	return primaryContainerId, nil
}

func validateAllComposeServicesRunning(projectName, challengeName string) error {
	psCmd := newDockerCmd("compose", "-p", projectName, "ps", "--format", "json")
	var psOutput bytes.Buffer
	psCmd.Stdout = &psOutput
	psCmd.Stderr = &psOutput

	if err := psCmd.Run(); err != nil {
		return fmt.Errorf("error checking container status after compose up for challenge %s. Output:\n%s", challengeName, psOutput.String())
	}

	output := strings.TrimSpace(psOutput.String())
	if output == "" {
		return fmt.Errorf("no services found after compose up for challenge %s", challengeName)
	}

	type ComposeService struct {
		ID      string `json:"ID"`
		Name    string `json:"Name"`
		Service string `json:"Service"`
		State   string `json:"State"`
		Status  string `json:"Status"`
	}

	var services []ComposeService
	var notRunningServices []string

	if strings.HasPrefix(output, "[") {
		if err := json.Unmarshal([]byte(output), &services); err != nil {
			return fmt.Errorf("failed to parse compose services JSON array for %s: %v", challengeName, err)
		}
	} else {
		for _, line := range strings.Split(output, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}

			var service ComposeService
			if err := json.Unmarshal([]byte(line), &service); err != nil {
				log.Warnf("Failed to parse compose service JSON: %v. Line: %s", err, line)
				continue
			}

			services = append(services, service)
		}
	}

	for _, service := range services {
		if service.State != "running" && !strings.HasPrefix(service.Status, "Up") {
			notRunningServices = append(notRunningServices, service.Service)
			log.Warnf("Service %s is not running. State: %s, Status: %s", service.Service, service.State, service.Status)
		} else {
			log.Debugf("Service %s (name: %s) is running with status: %s", service.Service, service.Name, service.Status)
		}
	}

	if len(services) == 0 {
		return fmt.Errorf("no services detected for challenge %s", challengeName)
	}

	if len(notRunningServices) > 0 {
		return fmt.Errorf("services not running for challenge %s: %v", challengeName, notRunningServices)
	}

	log.Debugf("Verified all %d services are running for challenge %s", len(services), challengeName)
	return nil
}

func getPrimaryComposeContainerId(projectName string) (string, error) {
	args := []string{"compose", "-p", projectName, "ps", "-q"}
	if _, instanced := utils.ExtractInstanceIDFromComposeProjectName(projectName); instanced {
		args = append(args, core.SSH_CONTAINER_COMPOSE)
	}
	psCmd := newDockerCmd(args...)
	var output bytes.Buffer
	psCmd.Stdout = &output

	if err := psCmd.Run(); err != nil {
		return "", fmt.Errorf("list containers for Compose project %s: %w", projectName, err)
	}

	containerIds := strings.Fields(strings.TrimSpace(output.String()))
	if len(containerIds) == 0 {
		return "", fmt.Errorf("no primary container found in Compose project %s", projectName)
	}

	// Return first 12 characters of the first container ID
	if len(containerIds[0]) >= 12 {
		return containerIds[0][:12], nil
	}
	return containerIds[0], nil
}

// ComposeDownProject runs docker compose down for an explicit -p project name (shared or instanced).
func ComposeDownProject(projectName string) error {
	log.Debugf("Stopping docker compose project %s", projectName)

	downCmd := newDockerCmd("compose", "-p", projectName, "down")
	var downOutput bytes.Buffer
	downCmd.Stdout = &downOutput
	downCmd.Stderr = &downOutput

	if err := downCmd.Run(); err != nil {
		return fmt.Errorf("docker compose down failed for project %s: %v. Output: %s", projectName, err, downOutput.String())
	}

	log.Debugf("Successfully stopped compose project %s", projectName)
	return nil
}

// ComposePurgeProject runs compose down with volumes/images removal for an explicit -p name.
func ComposePurgeProject(projectName string) error {
	log.Debugf("Purging docker compose project %s", projectName)

	purgeCmd := newDockerCmd("compose", "-p", projectName,
		"down", "--remove-orphans", "--volumes", "--rmi", "all")

	var purgeOutput bytes.Buffer
	purgeCmd.Stdout = &purgeOutput
	purgeCmd.Stderr = &purgeOutput

	if err := purgeCmd.Run(); err != nil {
		return fmt.Errorf("docker compose purge failed for project %s: %v. Output: %s", projectName, err, purgeOutput.String())
	}

	log.Debugf("Successfully purged compose project %s", projectName)
	return nil
}
