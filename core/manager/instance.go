package manager

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/cache"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	coreUtils "github.com/sdslabs/beastv4/core/utils"
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/pkg/remoteManager"
	"github.com/sdslabs/beastv4/utils"

	log "github.com/sirupsen/logrus"
)

func SpawnInstance(challengeName, userID, username string) (*cache.Instance, error) {
	log.Infof("Spawning instance of challenge %s for user %s", challengeName, userID)

	reservation, err := cache.ReserveSpawn(userID)
	if err != nil {
		return nil, err
	}
	defer reservation.Release()

	existingInstance, err := cache.GetUserInstance(userID, challengeName)
	if err == nil && existingInstance != nil {
		return existingInstance, fmt.Errorf("user already has an active instance of this challenge")
	}

	instanceCount, err := cache.CountUserInstances(userID)
	if err != nil {
		return nil, fmt.Errorf("count user instances: %w", err)
	} else if instanceCount >= cfg.Cfg.InstanceConfig.MaxInstancesPerUser {
		return nil, fmt.Errorf("maximum instances limit reached (%d)", cfg.Cfg.InstanceConfig.MaxInstancesPerUser)
	}

	challenge, err := database.QueryFirstChallengeEntry("name", challengeName)
	if err != nil {
		return nil, fmt.Errorf("failed to query challenge: %w", err)
	}

	challengeStagingDir := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, challengeName)
	configFile := filepath.Join(challengeStagingDir, core.CHALLENGE_CONFIG_FILE_NAME)

	config, err := cfg.LoadChallengeConfig(configFile)
	if err != nil {
		return nil, fmt.Errorf("failed to load challenge config: %w", err)
	}

	if err := config.Resources.ValidateRequiredFields(); err != nil {
		return nil, fmt.Errorf("invalid challenge resource limits: %w", err)
	}

	if !config.Challenge.Metadata.IsInstanced() {
		return nil, fmt.Errorf("challenge %s is not configured for instancing", challengeName)
	}

	if challenge.ImageId == "" && config.Challenge.Env.DockerCompose == "" {
		return nil, fmt.Errorf("challenge %s has not been committed (no image available)", challengeName)
	}

	serverDeployed := challenge.ServerDeployed
	if challenge.Status != core.DEPLOY_STATUS["deployed"] {
		return nil, fmt.Errorf("challenge %s is not deployed", challengeName)
	}
	if server, ok := cfg.Cfg.AvailableServers[serverDeployed]; !ok || !server.Active {
		return nil, fmt.Errorf("deployment worker %q is unavailable", serverDeployed)
	}

	instanceID := uuid.New().String()[:12]
	clearMarker, err := cache.MarkInstanceSpawning(instanceID)
	if err != nil {
		return nil, fmt.Errorf("mark instance spawning: %w", err)
	}
	defer clearMarker()

	expirationSeconds := config.Challenge.Metadata.GetInstanceExpiration()
	ttl := time.Duration(expirationSeconds) * time.Second

	var port uint32
	var hostPorts []uint32
	var containerID string
	var portOwner string
	var deploymentType string

	if config.Challenge.Env.DockerCompose != "" {
		err = config.Challenge.Env.LoadStagedComposePorts(challengeStagingDir)
		if err != nil {
			return nil, fmt.Errorf("failed to extract port variables from compose file: %s", err.Error())
		}

		ports, err := allocateInstancePortsCompose(serverDeployed, config.Challenge.Env)
		if err != nil {
			return nil, fmt.Errorf("failed to allocate instance ports: %s", err.Error())
		}

		port = ports[config.Challenge.Env.DefaultPortVar]
		for _, name := range config.Challenge.Env.PortVariables {
			hostPorts = append(hostPorts, ports[name])
		}

		containerID, err = deployInstanceFromCompose(instanceID, challengeName, &config, challengeStagingDir, serverDeployed, ports)
		portOwner = utils.ComposeDockerProjectNameInstanced(challengeName, instanceID)
		deploymentType = core.DEPLOYMENT_TYPES["docker_compose"]

		if err != nil {
			coreUtils.FreePortsOnHostCompose(serverDeployed, ports)
			return nil, err
		}

		if err := coreUtils.AssignPortsOnContainerToHostCompose(serverDeployed, portOwner, ports); err != nil {
			if cleanupErr := killInstanceContainer(containerID, deploymentType, instanceID, challengeName, serverDeployed); cleanupErr != nil {
				log.Warnf("failed to cleanup instance %s after port registration failure: %v", instanceID, cleanupErr)
			}
			coreUtils.FreePortsOnHostCompose(serverDeployed, ports)
			return nil, fmt.Errorf("failed to register instance ports: %w", err)
		}
	} else {
		err = config.Challenge.Env.ExtractPorts()
		if err != nil {
			return nil, fmt.Errorf("failed to extract port variables from compose file: %s", err.Error())
		}

		ports, err := allocateInstancePorts(serverDeployed, config.Challenge.Env)
		if err != nil {
			return nil, fmt.Errorf("failed to allocate instance ports: %s", err.Error())
		}

		hostPorts = ports
		var found bool
		found, port = utils.Uint32InIndexList(config.Challenge.Env.DefaultPort, config.Challenge.Env.Ports, ports)
		if !found {
			coreUtils.FreePortsOnHost(serverDeployed, ports)
			return nil, fmt.Errorf("failed to allocate instance port for challenge %s", challengeName)
		}

		containerID, err = deployInstanceContainer(instanceID, challengeName, challenge.ImageId, &config, serverDeployed, ports)
		portOwner = containerID
		deploymentType = core.DEPLOYMENT_TYPES["standard_docker"]

		if err != nil {
			coreUtils.FreePortsOnHost(serverDeployed, ports)
			return nil, fmt.Errorf("error while creating container for challenge %s: %s", challenge.Name, err.Error())
		}

		if err := coreUtils.AssignPortsOnContainerToHost(serverDeployed, containerID, ports); err != nil {
			if cleanupErr := killInstanceContainer(containerID, deploymentType, instanceID, challengeName, serverDeployed); cleanupErr != nil {
				log.Warnf("failed to cleanup instance %s after port registration failure: %v", instanceID, cleanupErr)
			}
			coreUtils.FreePortsOnHost(serverDeployed, ports)
			return nil, fmt.Errorf("failed to register instance ports: %w", err)
		}
	}

	now := time.Now()
	instance := &cache.Instance{
		InstanceID:     instanceID,
		ChallengeName:  challengeName,
		ContainerID:    containerID,
		PortOwner:      portOwner,
		Port:           hostPorts,
		DefaultPort:    port,
		UserID:         userID,
		Username:       username,
		CreatedAt:      now,
		ExpiresAt:      now.Add(ttl),
		DeploymentType: deploymentType,
		ServerDeployed: serverDeployed,
	}

	err = reservation.Publish(instance, ttl)
	if err != nil {
		if err := killInstanceContainer(containerID, deploymentType, instanceID, challengeName, serverDeployed); err != nil {
			return nil, fmt.Errorf("failed to kill instance container: %w", err)
		}
		if err := cache.FreeContainerPortsOnHost(serverDeployed, portOwner); err != nil {
			return nil, fmt.Errorf("failed to free container ports: %w", err)
		}

		return nil, fmt.Errorf("failed to save instance: %w", err)
	}

	log.Infof("Successfully spawned instance %s for user %s, challenge %s on port %d (server: %s)",
		instanceID, userID, challengeName, port, serverDeployed)

	return instance, nil
}

func KillInstance(instanceID string) error {
	instanceDeletionMutex.Lock()
	defer instanceDeletionMutex.Unlock()
	log.Infof("Killing instance %s", instanceID)

	instance, err := cache.GetInstance(instanceID)
	if err != nil {
		return fmt.Errorf("instance not found: %w", err)
	}

	err = killInstanceContainer(instance.ContainerID, instance.DeploymentType, instanceID, instance.ChallengeName, instance.ServerDeployed)
	if err != nil {
		return fmt.Errorf("kill instance %s: %w", instanceID, err)
	}

	err = cache.FreeContainerPortsOnHost(instance.ServerDeployed, instance.PortOwnerID())
	if err != nil {
		return fmt.Errorf("failed to free container ports: %w", err)
	}

	err = cache.DeleteInstance(instanceID)
	if err != nil {
		return fmt.Errorf("failed to delete instance from cache: %w", err)
	}

	log.Infof("Successfully killed instance %s", instanceID)
	return nil
}

// KillUserInstance kills a user's instance of a specific challenge
func KillUserInstance(userID, challengeName string) error {
	instance, err := cache.GetUserInstance(userID, challengeName)
	if err != nil {
		return fmt.Errorf("instance not found: %w", err)
	}

	return KillInstance(instance.InstanceID)
}

// ExtendInstance extends the lifetime of an instance
func ExtendInstance(instanceID string, additionalSeconds int64) error {
	// Check max extension limit
	maxExtension := cfg.Cfg.InstanceConfig.MaxExtension
	if additionalSeconds > maxExtension {
		additionalSeconds = maxExtension
	}

	additionalTime := time.Duration(additionalSeconds) * time.Second
	return cache.ExtendInstance(instanceID, additionalTime)
}

// GetInstance retrieves an instance by ID
func GetInstance(instanceID string) (*cache.Instance, error) {
	return cache.GetInstance(instanceID)
}

// GetUserInstance retrieves a user's instance of a challenge
func GetUserInstance(userID, challengeName string) (*cache.Instance, error) {
	return cache.GetUserInstance(userID, challengeName)
}

// GetUserInstances retrieves all instances for a user
func GetUserInstances(userID string) ([]*cache.Instance, error) {
	return cache.GetUserInstances(userID)
}

// GetAllInstances retrieves all active instances (admin only)
func GetAllInstances() ([]*cache.Instance, error) {
	return cache.GetAllInstances()
}

// GetChallengeInstances retrieves all active instances for a specific challenge
func GetChallengeInstances(challengeName string) ([]*cache.Instance, error) {
	return cache.GetChallengeInstances(challengeName)
}

// KillChallengeInstances kills all active instances of a challenge.
// This should be called when undeploying or purging a challenge.
func KillChallengeInstances(challengeName string) error {
	instances, err := cache.GetChallengeInstances(challengeName)
	if err != nil {
		return fmt.Errorf("failed to get instances for challenge %s: %w", challengeName, err)
	}

	if len(instances) == 0 {
		log.Debugf("No active instances found for challenge %s", challengeName)
		return nil
	}

	log.Infof("Killing %d active instance(s) for challenge %s", len(instances), challengeName)

	var lastErr error
	for _, instance := range instances {
		log.Infof("Killing instance %s for user %s (challenge: %s)",
			instance.InstanceID, instance.UserID, challengeName)

		if err := KillInstance(instance.InstanceID); err != nil {
			log.Warnf("Failed to kill instance %s: %v", instance.InstanceID, err)
			lastErr = err
		}
	}

	return lastErr
}

func allocateInstancePorts(host string, env cfg.ChallengeEnv) ([]uint32, error) {
	var firstPort, lastPort uint32
	var err error

	server := cfg.Cfg.AvailableServers[host]
	firstPort, lastPort, err = utils.ParsePortMapping(server.PortRange)

	if err != nil {
		return nil, fmt.Errorf("failed to parse port range: %w", err)
	}

	portRange := lastPort - firstPort + 1

	ports, err := cache.GetFreePortsOnHost(host, firstPort, portRange, len(env.Ports))
	if err != nil {
		return nil, fmt.Errorf("failed to allocate ports: %w", err)
	}

	return ports, nil
}

func allocateInstancePortsCompose(host string, env cfg.ChallengeEnv) (map[string]uint32, error) {
	var err error
	var firstPort, lastPort uint32

	server := cfg.Cfg.AvailableServers[host]
	firstPort, lastPort, err = utils.ParsePortMapping(server.PortRange)

	if err != nil {
		return nil, fmt.Errorf("failed to parse port range: %w", err)
	}

	portRange := lastPort - firstPort + 1

	allocatedPorts, err := cache.GetFreePortsOnHost(host, firstPort, portRange, len(env.PortVariables))
	if err != nil {
		return nil, fmt.Errorf("failed to allocate instance ports: %w", err)
	}

	ports := make(map[string]uint32, len(env.PortVariables))
	for i, portVariable := range env.PortVariables {
		ports[portVariable] = allocatedPorts[i]
	}

	return ports, nil
}

func deployInstanceContainer(instanceID, challengeName string, imageID string, config *cfg.BeastChallengeConfig, serverDeployed string, ports []uint32) (string, error) {
	// Instanced non compose challenges are managed by the container ID
	containerName := utils.ComposeDockerProjectNameInstanced(challengeName, instanceID)

	portMapping := make([]cr.PortMapping, len(ports))
	for i, port := range ports {
		portMapping[i] = cr.PortMapping{
			HostPort:      port,
			ContainerPort: config.Challenge.Env.Ports[i],
		}
	}

	var containerEnv []string
	for _, env := range config.Challenge.Env.EnvironmentVars {
		containerEnv = append(containerEnv, fmt.Sprintf("%s=%s", env.Key, filepath.Join(core.BEAST_DOCKER_CHALLENGE_DIR, env.Value)))
	}

	containerConfig := cr.CreateContainerConfig{
		PortMapping:   portMapping,
		MountsMap:     make(map[string]string),
		ImageId:       imageID,
		ContainerName: containerName,
		ChallengeName: challengeName,
		ContainerEnv:  containerEnv,
		Traffic:       config.Challenge.Env.TrafficType(),
		CPUsLimit:     config.Resources.CPUsLimit,
		CPUShares:     config.Resources.CPUShares,
		Memory:        config.Resources.Memory,
		PidsLimit:     config.Resources.PidsLimit,
		Labels: map[string]string{
			"beast.instance":    "true",
			"beast.instance.id": instanceID,
		},
	}

	var containerId string
	var err error

	if cfg.Cfg.UseLocalDockerDaemon(serverDeployed) {
		containerId, err = cr.CreateContainerFromImage(&containerConfig)
	} else {
		server := cfg.Cfg.AvailableServers[serverDeployed]
		containerId, err = remoteManager.CreateContainerFromImageRemote(containerConfig, server)
	}

	if err != nil {
		return "", fmt.Errorf("failed to create container: %w", err)
	}

	return containerId, nil
}

func deployInstanceFromCompose(instanceID, challengeName string, config *cfg.BeastChallengeConfig, stagingDir string, serverDeployed string, ports map[string]uint32) (string, error) {
	// Instanced compose challenges are managed by the projectName
	projectName := utils.ComposeDockerProjectNameInstanced(challengeName, instanceID)

	if cfg.Cfg.UseLocalDockerDaemon(serverDeployed) {
		primaryContainer, err := cr.DeployContainerFromCompose(challengeName, projectName, stagingDir, config.Challenge.Env.DockerCompose, ports)
		if err != nil {
			return "", fmt.Errorf("failed to deploy instance %s: %w", instanceID, err)
		}

		return primaryContainer, nil
	} else {
		server := cfg.Cfg.AvailableServers[serverDeployed]
		containerId, err := remoteManager.DeployContainerFromComposeRemote(challengeName, projectName, config.Challenge.Env.DockerCompose, server, ports)
		if err != nil {
			return "", fmt.Errorf("failed to deploy compose on remote: %w", err)
		}

		return containerId, nil
	}
}

func killInstanceContainer(containerID, deploymentType, instanceID, challengeName, serverDeployed string) error {
	if cfg.Cfg.UseLocalDockerDaemon(serverDeployed) {
		if deploymentType == core.DEPLOYMENT_TYPES["docker_compose"] {
			projectName := utils.ComposeDockerProjectNameInstanced(challengeName, instanceID)

			// managed by the projectName
			err := cr.ComposePurgeProject(projectName)
			if err != nil {
				return fmt.Errorf("docker compose down failed: %s", err.Error())
			}
		} else {
			// managed by the containerID
			err := cr.StopAndRemoveContainer(containerID)
			if err != nil {
				return fmt.Errorf("failed to stop container: %w", err)
			}
		}
	} else {
		server := cfg.Cfg.AvailableServers[serverDeployed]
		if deploymentType == core.DEPLOYMENT_TYPES["docker_compose"] {
			projectName := utils.ComposeDockerProjectNameInstanced(challengeName, instanceID)

			// managed by the projectName
			err := remoteManager.ComposePurgeProjectRemote(projectName, server)
			if err != nil {
				return fmt.Errorf("failed to stop compose on remote: %w", err)
			}
		} else {
			// managed by the containerID
			err := remoteManager.StopAndRemoveContainerRemote(containerID, server)
			if err != nil {
				return fmt.Errorf("failed to stop container on remote: %w", err)
			}
		}
	}

	return nil
}
