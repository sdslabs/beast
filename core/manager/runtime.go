package manager

import (
	"errors"
	"fmt"
	"hash/crc32"
	"path/filepath"
	"slices"
	"sync"

	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/cache"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/pkg/remoteManager"
	"github.com/sdslabs/beastv4/utils"
)

// Spawns may run together, but teardown must see every completed publication.
// Bound lock storage even for requests with arbitrary challenge names.
var lifecycleLocks [256]sync.RWMutex

func lifecycleLock(name string) *sync.RWMutex {
	return &lifecycleLocks[crc32.ChecksumIEEE([]byte(name))%uint32(len(lifecycleLocks))]
}

// Compose owns ports by project, Docker by container ID.
type challengeRuntime struct {
	host, id, owner, kind string
	ports                 []uint32
	defaultPort           uint32
}

// An empty instance ID starts the shared deployment.
func startRuntime(challenge *database.Challenge, config *cfg.BeastChallengeConfig, instanceID string) (*challengeRuntime, error) {
	host, name := challenge.ServerDeployed, challenge.Name
	server, ok := cfg.Cfg.AvailableServers[host]
	if !ok || !server.Active {
		return nil, fmt.Errorf("deployment worker %q is unavailable", host)
	}
	first, last, err := utils.ParsePortMapping(server.PortRange)
	if err != nil || last < first {
		return nil, fmt.Errorf("invalid port range on %s", host)
	}
	env := config.Challenge.Env
	count, index := len(env.Ports), slices.Index(env.Ports, env.DefaultPort)
	if env.DockerCompose != "" {
		count, index = len(env.PortVariables), slices.Index(env.PortVariables, env.DefaultPortVar)
	}
	if index < 0 {
		return nil, errors.New("missing default challenge port")
	}
	ports, err := cache.GetFreePortsOnHost(host, first, last-first+1, count)
	if err != nil {
		return nil, fmt.Errorf("allocate ports: %w", err)
	}
	r := &challengeRuntime{host: host, ports: ports, defaultPort: ports[index]}
	project := utils.ProjectNameNotInstanced(name)
	if instanceID != "" {
		project = utils.ComposeDockerProjectNameInstanced(name, instanceID)
	}
	local := cfg.Cfg.UseLocalDockerDaemon(host)
	if env.DockerCompose != "" {
		r.kind, r.owner = core.DEPLOYMENT_TYPES["docker_compose"], project
		mapping := make(map[string]uint32, count)
		for i, key := range env.PortVariables {
			mapping[key] = ports[i]
		}
		if local {
			stage := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, name)
			r.id, err = cr.DeployContainerFromCompose(name, project, stage, env.DockerCompose, mapping)
		} else {
			r.id, err = remoteManager.DeployContainerFromComposeRemote(name, project, env.DockerCompose, server, mapping)
		}
	} else {
		r.kind = core.DEPLOYMENT_TYPES["standard_docker"]
		container := cr.CreateContainerConfig{
			ImageId: challenge.ImageId, ContainerName: project, ChallengeName: name,
			Traffic: env.TrafficType(), CPUsLimit: config.Resources.CPUsLimit, CPUShares: config.Resources.CPUShares,
			Memory: config.Resources.Memory, PidsLimit: config.Resources.PidsLimit,
		}
		if instanceID != "" {
			container.Labels = map[string]string{"beast.instance": "true", "beast.instance.id": instanceID}
		}
		for i, port := range ports {
			container.PortMapping = append(container.PortMapping, cr.PortMapping{HostPort: port, ContainerPort: env.Ports[i]})
		}
		for _, v := range env.EnvironmentVars {
			container.ContainerEnv = append(container.ContainerEnv, v.Key+"="+filepath.Join(core.BEAST_DOCKER_CHALLENGE_DIR, v.Value))
		}
		if local {
			r.id, err = cr.CreateContainerFromImage(&container)
		} else {
			r.id, err = remoteManager.CreateContainerFromImageRemote(container, server)
		}
		r.owner = r.id
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("start %s: %w", name, err), cache.FreePortsOnHost(host, ports))
	}
	if err := cache.AssignPortsOnHostToContainer(host, r.owner, ports); err != nil {
		if stopErr := r.stop(); stopErr != nil {
			return nil, errors.Join(err, stopErr)
		}
		return nil, errors.Join(fmt.Errorf("register ports: %w", err), cache.FreePortsOnHost(host, ports))
	}
	return r, nil
}

func (r challengeRuntime) stop() error {
	local := cfg.Cfg.UseLocalDockerDaemon(r.host)
	server := cfg.Cfg.AvailableServers[r.host]
	if r.kind == core.DEPLOYMENT_TYPES["docker_compose"] {
		if local {
			return cr.ComposePurgeProject(r.owner)
		}
		return remoteManager.ComposePurgeProjectRemote(r.owner, server)
	}
	if local {
		return cr.StopAndRemoveContainer(r.id)
	}
	return remoteManager.StopAndRemoveContainerRemote(r.id, server)
}

func (r challengeRuntime) remove() error {
	if err := r.stop(); err != nil {
		return err
	}
	return cache.FreeContainerPortsOnHost(r.host, r.owner)
}
