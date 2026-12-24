package manager

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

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

const checkerArchive = core.SAD_CHECKER_DIR + ".tar.gz"

// ErrCheckInterrupted means the instance was torn down during a check, so the
// result says nothing about the player's solution.
var ErrCheckInterrupted = errors.New("instance was torn down during the check")

// instanceChecks lets a teardown tell the checks running on the same instance
// that it broke them. Neither waits for the other.
var instanceChecks = struct {
	sync.Mutex
	running     map[string]map[*bool]struct{} // Values point to "interrupted" flags.
	tearingDown map[string]struct{}
}{running: map[string]map[*bool]struct{}{}, tearingDown: map[string]struct{}{}}

// interruptChecks marks the instance's running checks, and refuses new ones
// until the returned function is called.
func interruptChecks(instanceID string) (done func()) {
	instanceChecks.Lock()
	defer instanceChecks.Unlock()
	instanceChecks.tearingDown[instanceID] = struct{}{}
	for interrupted := range instanceChecks.running[instanceID] {
		*interrupted = true
	}
	return func() {
		instanceChecks.Lock()
		defer instanceChecks.Unlock()
		delete(instanceChecks.tearingDown, instanceID)
	}
}

// checkInstance runs a check and returns ErrCheckInterrupted if a teardown may
// have made it fail. A pass is positive proof and stands.
func checkInstance(instanceID string, check func() (cr.ExecResult, error)) (cr.ExecResult, error) {
	interrupted := new(bool)
	instanceChecks.Lock()
	if _, ok := instanceChecks.tearingDown[instanceID]; ok {
		instanceChecks.Unlock()
		return cr.ExecResult{ExitCode: 1}, ErrCheckInterrupted
	}
	if instanceChecks.running[instanceID] == nil {
		instanceChecks.running[instanceID] = map[*bool]struct{}{}
	}
	instanceChecks.running[instanceID][interrupted] = struct{}{}
	instanceChecks.Unlock()
	defer func() {
		instanceChecks.Lock()
		defer instanceChecks.Unlock()
		delete(instanceChecks.running[instanceID], interrupted)
		if len(instanceChecks.running[instanceID]) == 0 {
			delete(instanceChecks.running, instanceID)
		}
	}()

	result, err := check()
	instanceChecks.Lock()
	defer instanceChecks.Unlock()
	if *interrupted && (err != nil || result.ExitCode != 0) {
		return result, errors.Join(ErrCheckInterrupted, err)
	}
	return result, err
}

// RunChallengeChecker runs a challenge's checker image against an instance.
// Exit code 0 means the player solved it. An error means the check did not
// complete and must not count as an attempt.
func RunChallengeChecker(challenge *database.Challenge, instance *cache.Instance) (cr.ExecResult, error) {
	return checkInstance(instance.InstanceID, func() (cr.ExecResult, error) {
		return runChallengeChecker(challenge, instance)
	})
}

func runChallengeChecker(challenge *database.Challenge, instance *cache.Instance) (cr.ExecResult, error) {
	failed := cr.ExecResult{ExitCode: 1}

	// A redeploy or purge must not replace the image while a check is using it.
	lock := lifecycleLock(challenge.Name)
	lock.RLock()
	defer lock.RUnlock()
	current, err := database.QueryFirstChallengeEntry("name", challenge.Name)
	if err != nil {
		return failed, fmt.Errorf("query challenge %s: %w", challenge.Name, err)
	}
	if current.CheckerImageId == "" {
		return failed, fmt.Errorf("challenge %s has no checker image", challenge.Name)
	}
	config, err := cfg.LoadChallengeConfig(filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, challenge.Name, core.CHALLENGE_CONFIG_FILE_NAME))
	if err != nil {
		return failed, fmt.Errorf("load challenge config: %w", err)
	}
	checker := config.Challenge.Checker
	if checker == nil {
		return failed, fmt.Errorf("challenge %s does not configure a checker", challenge.Name)
	}

	network, err := checkerNetwork(instance)
	if err != nil {
		return failed, fmt.Errorf("find checker network: %w", err)
	}
	run := cr.CheckerConfig{
		ImageID:    current.CheckerImageId,
		InstanceID: instance.InstanceID,
		Network:    network,
		Timeout:    time.Duration(checker.TimeoutSeconds()) * time.Second,
	}
	if checker.SharePID {
		run.PIDContainer = instance.ContainerID
	}
	if cfg.Cfg.UseLocalDockerDaemon(instance.ServerDeployed) {
		return cr.RunChecker(run)
	}
	return remoteManager.RunCheckerRemote(cfg.Cfg.AvailableServers[instance.ServerDeployed], run)
}

// checkerNetwork shares a single container's network, or joins the internal
// network of a Compose project so the checker can reach every service.
func checkerNetwork(instance *cache.Instance) (string, error) {
	if instance.DeploymentType != core.DEPLOYMENT_TYPES["docker_compose"] {
		return "container:" + instance.ContainerID, nil
	}
	if cfg.Cfg.UseLocalDockerDaemon(instance.ServerDeployed) {
		return cr.GetSingleInternalNetworkForContainer(instance.ContainerID, core.HYDRA_NETWORK_NAME)
	}
	server := cfg.Cfg.AvailableServers[instance.ServerDeployed]
	return remoteManager.GetSingleInternalNetworkForContainerRemote(server, instance.ContainerID, core.HYDRA_NETWORK_NAME)
}

// stageChecker keeps the checker's build context in its own archive, away from
// the challenge context that is built into the player's container.
func stageChecker(contextDir, stagingDir string, challenge cfg.Challenge) error {
	if challenge.Checker != nil {
		if err := utils.Tar(filepath.Join(contextDir, core.SAD_CHECKER_DIR), stagingDir, nil); err != nil {
			return fmt.Errorf("stage checker: %w", err)
		}
		return nil
	}
	// An ordinary challenge named "checker" owns the archive with this name.
	if filepath.Base(stagingDir) == core.SAD_CHECKER_DIR {
		return nil
	}
	return utils.RemoveFileIfExists(filepath.Join(stagingDir, checkerArchive))
}

// rejectCheckerAsset stops a challenge from publishing its checker for download.
func rejectCheckerAsset(contextDir, source, name string) error {
	checkerDir, err := filepath.EvalSymlinks(filepath.Join(contextDir, core.SAD_CHECKER_DIR))
	if err != nil {
		return fmt.Errorf("resolve checker directory: %w", err)
	}
	source, err = filepath.EvalSymlinks(source)
	if err != nil {
		return fmt.Errorf("resolve asset %q: %w", name, err)
	}
	relative, err := filepath.Rel(checkerDir, source)
	if err != nil {
		return err
	}
	if filepath.IsLocal(relative) {
		return fmt.Errorf("asset %q is part of the checker and cannot be published", name)
	}
	return nil
}

// replaceCheckerImage removes the previous checker image and, if the challenge
// still has a checker, builds and records the new one.
func replaceCheckerImage(challenge *database.Challenge, config *cfg.BeastChallengeConfig, stagingDir string, limits cr.BuildLimits, noCache bool) error {
	hadChecker := challenge.CheckerImageId != ""
	if err := coreUtils.CleanupCheckerImage(challenge); err != nil {
		return fmt.Errorf("remove previous checker image: %w", err)
	}
	local := cfg.Cfg.UseLocalDockerDaemon(challenge.ServerDeployed)
	server := cfg.Cfg.AvailableServers[challenge.ServerDeployed]
	remoteStage := filepath.Join(core.BEAST_REMOTE_GLOBAL_DIR, core.BEAST_STAGING_DIR, challenge.Name)

	if config.Challenge.Checker == nil {
		if hadChecker && !local && challenge.Name != core.SAD_CHECKER_DIR {
			// Staging syncs files to the worker but never deletes them there.
			if _, err := remoteManager.RunArgsOnServer(server, "rm", "-rf", "--",
				filepath.Join(remoteStage, checkerArchive), filepath.Join(remoteStage, core.SAD_CHECKER_DIR)); err != nil {
				return fmt.Errorf("remove previous checker files: %w", err)
			}
		}
		return nil
	}

	tag := utils.EncodeID(challenge.Name) + "-checker"
	var imageID string
	var output []byte
	var err error
	if local {
		archive := filepath.Join(stagingDir, checkerArchive)
		if err := utils.ValidateFileExists(archive); err != nil {
			return fmt.Errorf("checker is not staged: %w", err)
		}
		buffer, id, buildErr := cr.BuildImageFromTarContext(challenge.Name, tag, archive, core.DEFAULT_DOCKER_FILE, noCache, limits)
		if buffer != nil {
			output = buffer.Bytes()
		}
		imageID, err = id, buildErr
	} else {
		archive := filepath.Join(remoteStage, checkerArchive)
		if err := remoteManager.ValidateFileRemoteExists(server, archive); err != nil {
			return fmt.Errorf("checker is not staged on %s: %w", challenge.ServerDeployed, err)
		}
		output, imageID, err = remoteManager.BuildImageFromTarContextRemote(challenge.Name, tag, core.SAD_CHECKER_DIR, archive, core.DEFAULT_DOCKER_FILE, server, limits)
	}
	if output != nil {
		if logErr := writeBuildLog(stagingDir, challenge.Name+"-checker", output); logErr != nil {
			log.Warnf("Could not save checker build log for %s: %v", challenge.Name, logErr)
		}
	}
	if err != nil {
		return fmt.Errorf("build checker image: %w", err)
	}
	if imageID == "" {
		return fmt.Errorf("checker build for %s returned no image ID", challenge.Name)
	}
	if err := database.UpdateChallenge(challenge, map[string]any{"CheckerImageId": imageID}); err != nil {
		return fmt.Errorf("save checker image ID: %w", err)
	}
	return nil
}

// checkerImageReady reports whether an already built challenge can be deployed
// without another commit. Challenges without a staged checker always can.
func checkerImageReady(challenge *database.Challenge) (bool, error) {
	config, err := cfg.LoadChallengeConfig(filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, challenge.Name, core.CHALLENGE_CONFIG_FILE_NAME))
	if os.IsNotExist(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if config.Challenge.Checker == nil {
		return true, nil
	}
	if challenge.CheckerImageId == "" {
		return false, nil
	}
	return coreUtils.CheckerImageExists(challenge)
}
