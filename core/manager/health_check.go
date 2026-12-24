package manager

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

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

var instanceDeletionMutex sync.Mutex

// Check for static challenegs' assets to be present on staging server.
// At the time of writing, Beast deploys assets to localhost only.
// So it will check only on localhost
func CheckStaticChallenge(chall database.Challenge) error {
	return checkStaticChallengeContext(context.Background(), chall)
}

func checkStaticChallengeContext(ctx context.Context, chall database.Challenge) error {
	if chall.Assets == "" {
		return nil
	}

	assets := strings.Split(chall.Assets, core.DELIMITER)
	for _, asset := range assets {
		if err := ctx.Err(); err != nil {
			return err
		}
		filepath := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, chall.Name, core.BEAST_STATIC_FOLDER, asset)
		err := utils.ValidateFileExists(filepath)
		if err != nil {
			err = fmt.Errorf("static chall: %s not staged. Asset: %s Missing", chall.Name, asset)
			log.Error(err)
			return err
		}
	}
	return nil
}

func healthTCPProbe(ctx context.Context, host string, port int) (probes.ProbeResult, error) {
	if host == core.LOCALHOST {
		host = core.LOCALHOST_IP
	}
	dialer := net.Dialer{Timeout: time.Duration(core.DEFAULT_PROBE_TIMEOUT) * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return probes.Failure, err
	}
	if err := conn.Close(); err != nil {
		return probes.Unknown, err
	}
	return probes.Success, nil
}

// Keep both the TCP dial and SSH handshake cancellable. The existing remote
// manager wrappers have no context and can otherwise outlive the sweep.
func healthSSHClient(ctx context.Context, server config.AvailableServer) (*ssh.Client, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !server.Active {
		return nil, fmt.Errorf("server is inactive in config.toml")
	}
	callback, err := knownhosts.New(server.KnownHostsFile)
	if err != nil {
		return nil, err
	}
	key, err := os.ReadFile(server.SSHKeyPath)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return nil, err
	}
	address := net.JoinHostPort(server.Host, "22")
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	sshConn, channels, requests, err := ssh.NewClientConn(conn, address, &ssh.ClientConfig{
		User:            server.Username,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: callback,
	})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = sshConn.Close()
		return nil, err
	}
	return ssh.NewClient(sshConn, channels, requests), nil
}

// Check for container running or not.
func containerProber(chall database.Challenge) error {
	return containerProberContext(context.Background(), chall)
}

func containerProberContext(ctx context.Context, chall database.Challenge) error {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(core.DEFAULT_PROBE_TIMEOUT)*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	serverDeployed := chall.ServerDeployed
	if config.Cfg.UseLocalDockerDaemon(serverDeployed) {
		cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
		if err != nil {
			return err
		}
		defer cli.Close()
		containers, err := cli.ContainerList(ctx, types.ContainerListOptions{
			Filters: filters.NewArgs(filters.Arg("id", chall.ContainerId)),
		})
		if err != nil || len(containers) <= 0 {
			err = fmt.Errorf("error while searching for container with id %s on server: %s", chall.ContainerId, chall.ServerDeployed)
			return err
		}
	} else {
		server := config.Cfg.AvailableServers[chall.ServerDeployed]
		cli, err := healthSSHClient(ctx, server)
		if err != nil {
			return err
		}
		defer cli.Close()
		stop := context.AfterFunc(ctx, func() { _ = cli.Close() })
		defer stop()
		session, err := cli.NewSession()
		if err != nil {
			return err
		}
		defer session.Close()
		// Only the exit status is needed; do not retain remote command output.
		id := "'" + strings.ReplaceAll(chall.ContainerId, "'", "'\"'\"'") + "'"
		err = session.Run("test -n \"$(docker ps --filter id=" + id + " --format '{{.ID}}')\"")
		if err != nil {
			err = fmt.Errorf("error while searching for container with id %s on remote server: %s", chall.ContainerId, chall.ServerDeployed)
			return err
		}
	}
	return nil
}

// Check for challenge running or not
func ChallengesHealthProber(waitTime int) {
	challengesHealthProber(context.Background(), waitTime)
}

func challengesHealthProber(ctx context.Context, waitTime int) {
	if ctx.Err() != nil {
		return
	}
	log.Info("Starting Challenge Health Check prober.")
	var challs []database.Challenge
	err := database.Db.WithContext(ctx).Where(map[string]interface{}{
		"status":       core.DEPLOY_STATUS["deployed"],
		"health_check": 1,
	}).Find(&challs).Error

	if err != nil {
		log.Errorf("Error while querying challenges : %v", err)
		return
	}

	for _, chall := range challs {
		if ctx.Err() != nil {
			return
		}
		if chall.Instanced {
			continue // No shared container or port to probe.
		}
		if chall.Format != core.STATIC_CHALLENGE_TYPE_NAME {
			var allocatedPorts []database.Port
			err := database.Db.WithContext(ctx).Model(&chall).Association("Ports").Find(&allocatedPorts)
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
				result, err := healthTCPProbe(ctx, serverDeployed, port)
				if ctx.Err() != nil {
					return
				}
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
				err = containerProberContext(ctx, chall)
				if ctx.Err() != nil {
					return
				}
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
			err := checkStaticChallengeContext(ctx, chall)
			if ctx.Err() != nil {
				return
			}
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
	serverHealthProber(context.Background(), waitTime)
}

func serverHealthProber(ctx context.Context, waitTime int) {
	if ctx.Err() != nil {
		return
	}
	for serverDeployed, server := range config.Cfg.AvailableServers {
		if ctx.Err() != nil {
			return
		}
		if server.Active && !config.Cfg.UseLocalDockerDaemon(serverDeployed) {
			cli, err := healthSSHClient(ctx, server)
			if cli != nil {
				_ = cli.Close()
			}
			if ctx.Err() != nil {
				return
			}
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

func runHealthCheckCycle(waitTime int) {
	runHealthCheckCycleContext(context.Background(), waitTime)
}

func runHealthCheckCycleContext(ctx context.Context, waitTime int) {
	var group sync.WaitGroup
	checks := []func(){
		func() { challengesHealthProber(ctx, waitTime) },
		func() { serverHealthProber(ctx, waitTime) },
	}
	group.Add(len(checks))
	for _, check := range checks {
		go func(check func()) {
			defer group.Done()
			check()
		}(check)
	}
	group.Wait()
}

func BeastHealthCheckProber(ctx context.Context, waitTime int) {
	if waitTime <= 0 {
		log.Error("Health check interval must be positive")
		return
	}
	if ctx.Err() != nil {
		return
	}
	log.Info("Starting Health Check prober.")
	ticker := time.NewTicker(time.Duration(waitTime) * time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		runHealthCheckCycleContext(ctx, waitTime)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func InstanceCleanupProber(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	log.Info("Starting Instance Cleanup prober with event-driven expiry and reconciliation interval: ", core.DEFAULT_HEALTH_CHECK_TIME)
	subscriberDone := startInstanceExpirySubscriber(ctx)
	defer func() { <-subscriberDone }()
	ticker := time.NewTicker(core.DEFAULT_HEALTH_CHECK_TIME)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return
		}
		QueueExpiredInstances()
		ProcessInstanceDeletionQueue()
		CleanupOrphanedInstanceContainers()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func startInstanceExpirySubscriber(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	if err := cache.EnableKeyspaceExpiryNotifications(); err != nil {
		log.Warnf("Redis keyspace expiry notifications unavailable, relying on reconciliation: %v", err)
	}

	go func() {
		defer close(done)
		err := cache.SubscribeExpiredInstanceMarkers(ctx, func(instanceID string) {
			log.Infof("Instance expiry marker fired for %s, queueing cleanup", instanceID)
			if err := cache.QueueInstanceForDeletion(instanceID); err != nil {
				log.Warnf("Failed to queue expired instance %s from Redis event: %v", instanceID, err)
				return
			}
			ProcessInstanceDeletionQueue()
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Warnf("Redis expiry subscriber stopped, reconciliation will continue cleanup: %v", err)
		}
	}()
	return done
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

func ProcessInstanceDeletionQueue() {
	log.Debug("Processing instance deletion queue")

	ids, err := cache.PendingInstanceDeletions()
	if err != nil {
		log.Warnf("Read pending instance deletions: %v", err)
		return
	}
	for _, id := range ids {
		if err := KillInstance(id); err != nil {
			log.Warnf("Retry pending instance %s on next cleanup: %v", id, err)
		}
	}
}

func CleanupOrphanedInstanceContainers() {
	log.Debug("Checking for orphaned instance containers")

	cr.CleanupOrphans()
	cr.CleanupOrphanedComposeInstances()
	if err := cr.RemoveOverdueCheckers(); err != nil {
		log.Warnf("Failed to remove overdue checkers on %s, retrying on next cleanup: %v", core.LOCALHOST, err)
	}

	for serverDeployed, server := range config.Cfg.AvailableServers {
		if server.Active && !config.Cfg.UseLocalDockerDaemon(serverDeployed) {
			remoteManager.CleanupOrphanedOnServer(serverDeployed)
			remoteManager.CleanupOrphanedComposeInstancesOnServer(serverDeployed)
			if err := remoteManager.RemoveOverdueCheckersRemote(server); err != nil {
				log.Warnf("Failed to remove overdue checkers on %s, retrying on next cleanup: %v", serverDeployed, err)
			}
		}
	}
}
