package manager

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/cache"
	"github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/pkg/notify"
	"github.com/sdslabs/beastv4/pkg/probes"
	"github.com/sdslabs/beastv4/pkg/remoteManager"
	"github.com/sdslabs/beastv4/utils"
	log "github.com/sirupsen/logrus"
)

var HEALTH_CHECKER = false
var (
	instanceCleanupOnce          sync.Once
	instanceExpirySubscriberOnce sync.Once
)

// Check for static challenegs' assets to be present on staging server.
// At the time of writing, Beast deploys assets to localhost only.
// So it will check only on localhost
func CheckStaticChallenge(chall database.Challenge) error {
	if chall.Assets == "" {
		return nil
	}

	stagingDir := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, chall.Name)
	assetRoot := stagingDir

	var challConfig config.BeastChallengeConfig
	configPath := filepath.Join(stagingDir, core.CHALLENGE_CONFIG_FILE_NAME)
	if _, err := toml.DecodeFile(configPath, &challConfig); err == nil {
		if staticDir := strings.TrimSpace(challConfig.Challenge.Env.StaticContentDir); staticDir != "" {
			cleanStaticDir := filepath.Clean(filepath.FromSlash(staticDir))
			if cleanStaticDir != "." {
				resolvedRoot, resolveErr := utils.ResolvePathWithin(stagingDir, cleanStaticDir)
				if resolveErr != nil {
					log.Error(resolveErr)
					return fmt.Errorf("static chall: %s invalid static_dir: %w", chall.Name, resolveErr)
				}
				assetRoot = resolvedRoot
			}
		}
	}

	assets := utils.SplitDelimited(chall.Assets, core.DELIMITER)
	for _, asset := range assets {
		cleanAsset := filepath.Clean(filepath.FromSlash(asset))
		assetPath, err := utils.ResolvePathWithin(assetRoot, cleanAsset)
		if err != nil {
			err = fmt.Errorf("static chall: %s not staged. Asset: %s Missing", chall.Name, asset)
			log.Error(err)
			return err
		}
		if err := utils.ValidateFileExists(assetPath); err != nil {
			err = fmt.Errorf("static chall: %s not staged. Asset: %s Missing", chall.Name, asset)
			log.Error(err)
			return err
		}
	}
	return nil
}

// Check for container running or not.
func containerProber(chall database.Challenge) error {
	serverDeployed := chall.ServerDeployed
	if chall.DeploymentType == core.DEPLOYMENT_TYPES["docker_compose"] {
		projectName := utils.ProjectNameNotInstanced(chall.Name)
		if config.Cfg.UseLocalDockerDaemon(serverDeployed) {
			return cr.VerifyComposeProjectRunning(projectName)
		}
		server := config.Cfg.AvailableServers[chall.ServerDeployed]
		return remoteManager.VerifyComposeProjectRunningRemote(projectName, server)
	}

	if config.Cfg.UseLocalDockerDaemon(serverDeployed) {
		containers, err := cr.SearchRunningContainerByFilter(map[string]string{"id": chall.ContainerId})
		if err != nil || len(containers) <= 0 {
			err = fmt.Errorf("error while searching for container with id %s on server: %s", chall.ContainerId, chall.ServerDeployed)
			return err
		}
	} else {
		server := config.Cfg.AvailableServers[chall.ServerDeployed]
		containers, err := remoteManager.SearchRunningContainerByFilterRemote(map[string]string{"id": chall.ContainerId}, server)
		if err != nil || len(containers) <= 0 {
			err = fmt.Errorf("error while searching for container with id %s on remote server: %s", chall.ContainerId, chall.ServerDeployed)
			return err
		}
	}
	return nil
}

// Check for challenge running or not
func ChallengesHealthProber(waitTime int) {
	log.Info("Starting Challenge Health Check prober.")
	challs, err := database.QueryChallengeEntriesMap(map[string]interface{}{
		"status":       core.DEPLOY_STATUS["deployed"],
		"health_check": 1,
	})

	if err != nil {
		log.Errorf("Error while querying challenges : %v", err)
		return
	}

	for _, chall := range challs {
		if chall.Format != core.STATIC_CHALLENGE_TYPE_NAME {
			allocatedPorts, err := database.GetAllocatedPorts(chall)
			if err != nil {
				log.Errorf("Error while accessing database : %v", err)
				continue
			}

			log.Debugf("Doing HealthCheck Probe for %s", chall.Name)

			// Do a better job at health probing mechanism.
			if len(allocatedPorts) > 0 {
				port := int(allocatedPorts[0].PortNo)
				serverDeployed := chall.ServerDeployed
				if config.Cfg.UseLocalDockerDaemon(serverDeployed) {
					serverDeployed = core.LOCALHOST
				} else if s, ok := config.Cfg.AvailableServers[serverDeployed]; ok {
					serverDeployed = s.Host
				}
				prober := probes.NewTcpProber()
				result, err := prober.Probe(serverDeployed, port, time.Duration(core.DEFAULT_PROBE_TIMEOUT)*time.Second)
				if err != nil {
					msg := fmt.Sprintf("NETWORK HEALTH CHECK %s: %s : %s", result, chall.Name, err)
					log.WithFields(log.Fields{
						"ChallName": chall.Name,
					}).Error(msg)
					go notify.SendNotification(notify.Error, msg)
				} else {
					log.WithFields(log.Fields{
						"ChallName": chall.Name,
					}).Info("NETWORK HEALTH CHECK returned success.")
				}
				err = containerProber(chall)
				if err != nil {
					msg := fmt.Sprintf("CONTAINER HEALTH CHECK %s: %s : %s", result, chall.Name, err)
					log.WithFields(log.Fields{
						"ChallName": chall.Name,
					}).Error(msg)
					go notify.SendNotification(notify.Error, msg)
				} else {
					log.WithFields(log.Fields{
						"ChallName": chall.Name,
					}).Info("CONTAINER HEALTH CHECK returned success.")
				}
			}
		} else {
			err := CheckStaticChallenge(chall)
			if err != nil {
				msg := fmt.Sprintf("HEALTHCHECK Failure: %s : %s", chall.Name, err)
				log.WithFields(log.Fields{
					"ChallName": chall.Name,
				}).Error(msg)
				go notify.SendNotification(notify.Error, msg)
			}
		}
	}
}

// Check for Remote Server running or not
func ServerHealthProber(waitTime int) {
	for serverDeployed, server := range config.Cfg.AvailableServers {
		if server.Active && !config.Cfg.UseLocalDockerDaemon(serverDeployed) {
			err := remoteManager.PingServer(server)
			if err != nil {
				msg := fmt.Sprintf("SERVER HEALTH CHECK Faliure: %s : %s", server.Host, err)
				log.WithFields(log.Fields{
					"ChallName": server.Host,
				}).Error(msg)
				go notify.SendNotification(notify.Error, msg)
			} else {
				log.WithFields(log.Fields{
					"ChallName": server.Host,
				}).Info("SERVER HEALTH CHECK returned success.")
			}
		}
	}
}

func BeastHeathCheckProber(waitTime int) {
	if !HEALTH_CHECKER {
		log.Info("Starting Health Check prober.")
		HEALTH_CHECKER = true

		go InstanceCleanupProber()

		for {
			go ChallengesHealthProber(waitTime)
			go ServerHealthProber(waitTime)
			go database.BackupDatabase()
			go cache.BackupCache()
			time.Sleep(time.Duration(waitTime) * time.Second)
		}
	} else {
		log.Warn("Health Checker Already Running. Not Starting Again")
	}
}

func InstanceCleanupProber() {
	started := false
	instanceCleanupOnce.Do(func() {
		started = true
	})
	if !started {
		log.Warn("Instance cleanup prober already running. Not starting again")
		return
	}

	log.Info("Starting Instance Cleanup prober with event-driven expiry and reconciliation interval: ", core.DEFAULT_HEALTH_CHECK_TIME)
	startInstanceExpirySubscriber()

	for {
		ProcessInstanceDeletionQueue()
		CleanupOrphanedInstanceContainers()
		QueueExpiredInstances()
		time.Sleep(core.DEFAULT_HEALTH_CHECK_TIME)
	}
}

func startInstanceExpirySubscriber() {
	instanceExpirySubscriberOnce.Do(func() {
		if err := cache.EnableKeyspaceExpiryNotifications(); err != nil {
			log.Warnf("Redis keyspace expiry notifications unavailable, relying on reconciliation: %v", err)
		}

		go func() {
			err := cache.SubscribeExpiredInstanceMarkers(context.Background(), func(instanceID string) {
				log.Infof("Instance expiry marker fired for %s, queueing cleanup", instanceID)
				if err := cache.QueueInstanceForDeletion(instanceID); err != nil {
					log.Warnf("Failed to queue expired instance %s from Redis event: %v", instanceID, err)
					return
				}
				ProcessInstanceDeletionQueue()
			})
			if err != nil {
				log.Warnf("Redis expiry subscriber stopped, reconciliation will continue cleanup: %v", err)
			}
		}()
	})
}

func QueueExpiredInstances() {
	log.Debug("Checking for expired instances")

	expired, err := cache.GetExpiredInstances()
	if err != nil {
		log.Warnf("Failed to get expired instances: %v", err)
		return
	}

	for _, instance := range expired {
		log.Infof("Instance %s expired (challenge: %s, user: %s), queueing for deletion",
			instance.InstanceID, instance.ChallengeName, instance.UserID)

		err := cache.QueueInstanceForDeletion(instance.InstanceID)
		if err != nil {
			log.Warnf("Failed to queue instance %s for deletion: %v", instance.InstanceID, err)
		}
	}
}

var instanceDeletionMutex sync.Mutex

func ProcessInstanceDeletionQueue() {
	instanceDeletionMutex.Lock()
	defer instanceDeletionMutex.Unlock()
	log.Debug("Processing instance deletion queue")

	for i := 0; i < 10; i++ {
		instance, err := cache.PopInstanceForDeletion()
		if err != nil {
			log.Warnf("Error popping from deletion queue: %v", err)
			return
		}

		if instance == nil {
			return
		}

		log.Infof("Processing deletion for instance %s (challenge: %s, container: %s, server: %s)",
			instance.InstanceID, instance.ChallengeName, instance.ContainerID, instance.ServerDeployed)

		if _, err := cache.GetInstance(instance.InstanceID); err != nil {
			log.Debugf("Skipping stale deletion queue item for instance %s: %v", instance.InstanceID, err)
			continue
		}

		err = killInstanceContainer(instance.ContainerID, instance.DeploymentType, instance.InstanceID, instance.ChallengeName, instance.ServerDeployed)
		if err != nil {
			log.Warnf("Failed to kill container for instance %s: %v", instance.InstanceID, err)
			if restoreErr := cache.RestoreQueuedInstance(instance); restoreErr != nil {
				log.Warnf("Failed to restore metadata for instance %s after cleanup failure: %v", instance.InstanceID, restoreErr)
			}
			continue
		}

		log.Infof("Successfully killed container for instance %s", instance.InstanceID)

		if err := cache.FreeContainerPortsOnHost(instance.ServerDeployed, instance.PortOwnerID()); err != nil {
			log.Warnf("Failed to free ports for instance %s: %v", instance.InstanceID, err)
			if restoreErr := cache.RestoreQueuedInstance(instance); restoreErr != nil {
				log.Warnf("Failed to restore metadata for instance %s after port cleanup failure: %v", instance.InstanceID, restoreErr)
			}
			continue
		}
		if err := cache.DeleteInstanceMetadata(instance.InstanceID); err != nil {
			log.Warnf("Failed to delete metadata for instance %s: %v", instance.InstanceID, err)
		}
	}

	queueLen, _ := cache.GetDeletionQueueLength()
	if queueLen > 0 {
		log.Debugf("Deletion queue still has %d items, will process in next cycle", queueLen)
	}
}

func CleanupOrphanedInstanceContainers() {
	log.Debug("Checking for orphaned instance containers")

	cr.CleanupOrphans()
	cr.CleanupOrphanedComposeInstances()

	for serverDeployed, server := range config.Cfg.AvailableServers {
		if server.Active && !config.Cfg.UseLocalDockerDaemon(serverDeployed) {
			remoteManager.CleanupOrphanedOnServer(serverDeployed)
			remoteManager.CleanupOrphanedComposeInstancesOnServer(serverDeployed)
		}
	}
}
