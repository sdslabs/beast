package manager

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/cache"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"

	log "github.com/sirupsen/logrus"
)

func SpawnInstance(challengeName, userID, username, userSSHKey string) (*cache.Instance, error) {
	log.Infof("Spawning instance of challenge %s for user %s", challengeName, userID)

	reservation, err := cache.ReserveSpawn(userID)
	if err != nil {
		return nil, err
	}
	defer reservation.Release()

	existingInstance, err := cache.GetUserInstance(userID, challengeName)
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, fmt.Errorf("check active instance: %w", err)
	}
	if existingInstance != nil {
		return existingInstance, fmt.Errorf("user already has an active instance of this challenge")
	}

	instanceCount, err := cache.CountUserInstances(userID)
	if err != nil {
		return nil, fmt.Errorf("count user instances: %w", err)
	} else if instanceCount >= cfg.Cfg.InstanceConfig.MaxInstancesPerUser {
		return nil, fmt.Errorf("maximum instances limit reached (%d)", cfg.Cfg.InstanceConfig.MaxInstancesPerUser)
	}

	lock := lifecycleLock(challengeName)
	lock.RLock()
	defer lock.RUnlock()
	challenge, err := database.QueryFirstChallengeEntry("name", challengeName)
	if err != nil {
		return nil, fmt.Errorf("failed to query challenge: %w", err)
	}

	if !challenge.Instanced || challenge.Status != core.DEPLOY_STATUS["deployed"] {
		return nil, fmt.Errorf("challenge %s is not deployed for instancing", challengeName)
	}
	challengeStagingDir := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, challengeName)
	configFile := filepath.Join(challengeStagingDir, core.CHALLENGE_CONFIG_FILE_NAME)

	config, err := cfg.LoadChallengeConfig(configFile)
	if err != nil {
		return nil, fmt.Errorf("failed to load challenge config: %w", err)
	}

	if err := config.RestoreRuntime(challengeStagingDir); err != nil {
		return nil, fmt.Errorf("restore challenge runtime: %w", err)
	}

	if !config.Challenge.Metadata.Instanced {
		return nil, fmt.Errorf("challenge %s is not configured for instancing", challengeName)
	}

	if challenge.ImageId == "" && config.Challenge.Env.DockerCompose == "" {
		return nil, fmt.Errorf("challenge %s has not been committed (no image available)", challengeName)
	}

	if config.Challenge.Checker != nil {
		if strings.TrimSpace(userSSHKey) == "" {
			return nil, fmt.Errorf("challenge %s is played over SSH; add an SSH public key to your account first", challengeName)
		}
		if challenge.CheckerImageId == "" {
			return nil, fmt.Errorf("challenge %s has no checker image; it must be redeployed", challengeName)
		}
	}

	serverDeployed := challenge.ServerDeployed
	instanceID := uuid.New().String()[:12]
	clearMarker, err := cache.MarkInstanceSpawning(instanceID)
	if err != nil {
		return nil, fmt.Errorf("mark instance spawning: %w", err)
	}
	defer clearMarker()

	expirationSeconds := config.Challenge.Metadata.GetInstanceExpiration()
	ttl := time.Duration(expirationSeconds) * time.Second

	runtime, err := startInstanceRuntime(&challenge, &config, instanceID, userSSHKey)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	instance := &cache.Instance{
		InstanceID:     instanceID,
		ChallengeName:  challengeName,
		ContainerID:    runtime.id,
		PortOwner:      runtime.owner,
		Port:           runtime.ports,
		DefaultPort:    runtime.defaultPort,
		UserID:         userID,
		Username:       username,
		CreatedAt:      now,
		ExpiresAt:      now.Add(ttl),
		DeploymentType: runtime.kind,
		ServerDeployed: serverDeployed,
	}

	// Publish can commit even when its reply is lost. Rollback must not replace
	// that instance's metadata or acknowledge away its user lease.
	runtime.cleanupID = uuid.NewString()
	if err := reservation.Publish(instance, ttl); err != nil {
		return nil, errors.Join(fmt.Errorf("publish instance: %w", err), runtime.remove())
	}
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

	defer interruptChecks(instanceID)()

	// Release only ports still indexed to this owner. Replaying instance.Port
	// after a metadata-deletion failure could free ports already reassigned.
	runtime := challengeRuntime{host: instance.ServerDeployed, id: instance.ContainerID, owner: instance.PortOwnerID(), kind: instance.DeploymentType}
	if err := runtime.remove(); err != nil {
		return fmt.Errorf("kill instance %s: %w", instanceID, err)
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
