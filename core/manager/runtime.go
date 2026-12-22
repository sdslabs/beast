package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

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
	challenge, cleanupID  string
	ports                 []uint32
	defaultPort           uint32
	cleanupPrepared       bool
	cleanupPreparationErr error
}

// An empty instance ID starts the shared deployment.
func startRuntime(challenge *database.Challenge, config *cfg.BeastChallengeConfig, instanceID string) (*challengeRuntime, error) {
	host, name := challenge.ServerDeployed, challenge.Name
	// The caller holds the local lifecycle lock. A queued shared Compose
	// project must be gone before its reusable name can identify a new runtime.
	pending, err := cache.PendingInstanceDeletions()
	if err != nil {
		return nil, fmt.Errorf("check pending runtime cleanup: %w", err)
	}
	for _, id := range pending {
		instance, err := cache.GetInstance(id)
		if err != nil {
			return nil, fmt.Errorf("read pending runtime cleanup %s: %w", id, err)
		}
		if instance.ChallengeName == name {
			return nil, fmt.Errorf("challenge %s has pending runtime cleanup", name)
		}
	}
	server, ok := cfg.Cfg.AvailableServers[host]
	if !ok || !server.Active {
		return nil, fmt.Errorf("deployment worker %q is unavailable", host)
	}
	// Only checker instances leave the default network and hardening. Their
	// players need sshd and maybe sudo, so hydra must be there to contain them.
	checker := instanceID != "" && config.Challenge.Checker != nil
	if checker {
		if err := verifyHydraNetwork(host); err != nil {
			return nil, fmt.Errorf("verify player network on %s: %w", host, err)
		}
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
	cleanupID := instanceID
	if cleanupID == "" {
		cleanupID = uuid.NewString()
	}
	r := &challengeRuntime{host: host, challenge: name, cleanupID: cleanupID, ports: ports, defaultPort: ports[index]}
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
		if checker {
			container.ContainerNetwork = core.HYDRA_NETWORK_NAME
			container.CapAdd = utils.InstanceCapabilities
			container.AllowPrivilegeEscalation = config.Challenge.Checker.Sudo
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
		var cleanupErr *cr.ContainerStartCleanupError
		if local && errors.As(err, &cleanupErr) {
			// The local client already tried rollback with a fresh context.
			// Keep the actual ID and reservation until a later removal succeeds.
			r.id, r.owner = cleanupErr.ContainerID, cleanupErr.ContainerID
			return r, errors.Join(fmt.Errorf("start %s: %w", name, err), r.retainForCleanup())
		}
		r.owner = r.id
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("start %s: %w", name, err), cache.FreePortsOnHost(host, ports))
	}
	if err := cache.AssignPortsOnHostToContainer(host, r.owner, ports); err != nil {
		return r, errors.Join(fmt.Errorf("register ports: %w", err), r.remove())
	}
	return r, nil
}

// startInstanceRuntime starts a player's instance. For checker challenges it
// also lets the player in over SSH, and removes the runtime if that fails.
func startInstanceRuntime(challenge *database.Challenge, config *cfg.BeastChallengeConfig, instanceID, playerKey string) (*challengeRuntime, error) {
	runtime, err := startRuntime(challenge, config, instanceID)
	if err != nil || config.Challenge.Checker == nil {
		return runtime, err
	}
	if err := runtime.connectPlayer(playerKey); err != nil {
		return nil, errors.Join(fmt.Errorf("set up player SSH for %s: %w", challenge.Name, err), runtime.remove())
	}
	return runtime, nil
}

// connectPlayer authorizes the player's key in the container they log in to.
// Compose projects may list another service first, so select the SSH service.
func (r *challengeRuntime) connectPlayer(playerKey string) error {
	local := cfg.Cfg.UseLocalDockerDaemon(r.host)
	server := cfg.Cfg.AvailableServers[r.host]
	if r.kind == core.DEPLOYMENT_TYPES["docker_compose"] {
		var id string
		var err error
		if local {
			id, err = cr.ComposeServiceContainer(r.owner, core.SSH_CONTAINER_COMPOSE)
		} else {
			id, err = remoteManager.ComposeServiceContainerRemote(server, r.owner, core.SSH_CONTAINER_COMPOSE)
		}
		if err != nil {
			return fmt.Errorf("find %s service: %w", core.SSH_CONTAINER_COMPOSE, err)
		}
		r.id = id
	}
	if local {
		return cr.StartPlayerSSH(r.id, playerKey)
	}
	return remoteManager.StartPlayerSSHRemote(server, r.id, playerKey)
}

func verifyHydraNetwork(host string) error {
	if cfg.Cfg.UseLocalDockerDaemon(host) {
		return cr.VerifyHydraNetwork(core.HYDRA_NETWORK_NAME, core.HYDRA_BRIDGE_NAME)
	}
	return remoteManager.VerifyHydraNetworkRemote(cfg.Cfg.AvailableServers[host], core.HYDRA_NETWORK_NAME, core.HYDRA_BRIDGE_NAME)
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

func (r *challengeRuntime) remove() error {
	if r.cleanupID != "" {
		// Keep the local deletion worker out of this preparation/release/ack.
		// KillInstance already holds this mutex and has no temporary cleanup ID.
		instanceDeletionMutex.Lock()
		defer instanceDeletionMutex.Unlock()
		if err := r.retainForCleanup(); err != nil {
			return err
		}
	}
	if err := r.stop(); err != nil {
		return err
	}
	if cache.Cache == nil {
		return fmt.Errorf("free ports for runtime %s on %s: Redis unavailable", r.id, r.host)
	}
	// Never rebuild ownership after this call: an error may mean the release
	// executed but its reply was lost. Retries use only the surviving index.
	if err := cache.FreeContainerPortsOnHost(r.host, r.owner); err != nil {
		return err
	}
	if r.cleanupID != "" {
		return cache.DeleteInstance(r.cleanupID)
	}
	return nil
}

// Failed starts and failed publication rollbacks share the durable deletion
// worker. Cleanup records create no user lease; metadata and ownership survive a
// controller restart until KillInstance confirms removal, provided this write
// succeeds. A crash or Redis outage before persistence can still leave a runtime
// with reserved ports but no retry record; this is not a precreation journal.
func (r *challengeRuntime) retainForCleanup() error {
	if r.cleanupPrepared {
		return r.cleanupPreparationErr
	}
	if r.cleanupID == "" {
		// Already-published instances have durable metadata and are retried by
		// their caller/deletion queue; do not create a second cleanup owner.
		return nil
	}
	instance := cache.Instance{
		InstanceID: r.cleanupID, ChallengeName: r.challenge, ContainerID: r.id,
		PortOwner: r.owner, Port: r.ports, DefaultPort: r.defaultPort,
		ServerDeployed: r.host, DeploymentType: r.kind, ExpiresAt: time.Now(),
	}
	data, err := json.Marshal(instance)
	if err != nil {
		return err
	}
	if cache.Cache == nil {
		return fmt.Errorf("cannot persist cleanup %s for %s on %s: Redis unavailable", r.cleanupID, r.id, r.host)
	}
	if _, err := cache.PendingInstanceDeletions(); err != nil {
		return fmt.Errorf("prepare cleanup queue for runtime %s on %s (ports remain reserved): %w", r.id, r.host, err)
	}
	keys := []string{utils.InstanceToKey(r.cleanupID), utils.InstanceDeletionQueue, utils.ContainerToKey(r.host, r.owner)}
	args := []any{data, r.cleanupID}
	for _, port := range r.ports {
		args = append(args, port)
	}
	// Validate key types before writing: Redis scripts do not roll back errors.
	err = cache.Cache.Eval(context.Background(), `
		redis.call("GET", KEYS[1])
		redis.call("SISMEMBER", KEYS[2], ARGV[2])
		redis.call("SISMEMBER", KEYS[3], "")
		redis.call("SET", KEYS[1], ARGV[1])
		redis.call("SADD", KEYS[2], ARGV[2])
		for i = 3, #ARGV do redis.call("SADD", KEYS[3], ARGV[i]) end
		return 1`, keys, args...).Err()
	// Even a failed reply may have queued cleanup that the worker can finish.
	// Do not replay preparation from this object and resurrect its ownership.
	r.cleanupPrepared = true
	if err != nil {
		r.cleanupPreparationErr = fmt.Errorf("persist cleanup %s for runtime %s on %s (ports remain reserved): %w", r.cleanupID, r.id, r.host, err)
		return r.cleanupPreparationErr
	}
	return nil
}
