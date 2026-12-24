package manager

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/sdslabs/beastv4/core"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	coreUtils "github.com/sdslabs/beastv4/core/utils"
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/pkg/notify"
	"github.com/sdslabs/beastv4/pkg/remoteManager"
	"github.com/sdslabs/beastv4/utils"

	log "github.com/sirupsen/logrus"
)

// Run the staging step for the pipeline, this functions assumes the
// directory of the challenge wihch will be staged.
func stageChallenge(challengeDir string, config *cfg.BeastChallengeConfig) error {
	log.Debug("Starting staging stage of deploy pipeline")
	contextDir, err := getContextDirPath(challengeDir)
	if err != nil {
		return err
	}
	challengeName := filepath.Base(contextDir)

	log.Debugf("Found context directory for deploy : %s", contextDir)
	stagingDir := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, challengeName)
	if err = utils.CreateIfNotExistDir(stagingDir); err != nil {
		return err
	}

	log.Debugf("Staging challenge to directory : %s", stagingDir)

	challengeConfig := filepath.Join(contextDir, core.CHALLENGE_CONFIG_FILE_NAME)
	log.Debugf("Reading challenge config from : %s", challengeConfig)

	if config.Challenge.Env.DockerCompose != "" {
		data, err := json.Marshal(config.Challenge.Env.PortVariables)
		if err != nil {
			return err
		}
		portFile := filepath.Join(stagingDir, "compose-ports.json")
		if err := utils.RemoveFileIfExists(portFile); err != nil {
			return err
		}
		if err := os.WriteFile(portFile, data, 0600); err != nil {
			return fmt.Errorf("stage Compose ports: %w", err)
		}
	}

	if err := stageAssets(contextDir, stagingDir, config.Challenge); err != nil {
		return err
	}
	if config.Challenge.Metadata.Type != core.STATIC_CHALLENGE_TYPE_NAME {
		skip := []string{filepath.Join(contextDir, core.HIDDEN)}
		if dir := config.Challenge.Env.StaticContentDir; dir != "" {
			skip = append(skip, filepath.Join(contextDir, dir))
		}
		if config.Challenge.Checker != nil {
			skip = append(skip, filepath.Join(contextDir, core.SAD_CHECKER_DIR))
		}
		if err := utils.Tar(contextDir, stagingDir, skip); err != nil {
			return err
		}
	}
	if err := stageChecker(contextDir, stagingDir, config.Challenge); err != nil {
		return err
	}

	log.Debugf("Copying challenge config to staging directory")
	if err := utils.RemoveFileIfExists(filepath.Join(stagingDir, core.CHALLENGE_CONFIG_FILE_NAME)); err != nil {
		return fmt.Errorf("remove previous staged challenge config: %w", err)
	}
	err = utils.CopyFile(challengeConfig, filepath.Join(stagingDir, core.CHALLENGE_CONFIG_FILE_NAME))
	if err != nil {
		return fmt.Errorf("error while copying challenge config to staging : %s", err)
	}

	log.Debugf("Staging for challenge %s complete", filepath.Base(challengeDir))
	return nil
}

// Commit the challenge as a docker image removing the previously existing image
// This first checks if there is an existing image for the challenge that exist
// if it exists then first the new image is created and then the old image is removed.
//
// stagedPath is the complete path to the tar file for the challenge in the staging dir
func commitChallenge(challenge *database.Challenge, config cfg.BeastChallengeConfig, stagedPath string, noCache bool) error {
	challengeName := config.Challenge.Metadata.Name
	challengeStagingDir := filepath.Dir(stagedPath)

	log.Debug("Starting commit stage for the challenge")
	err := utils.ValidateFileExists(stagedPath)
	if err != nil {
		return err
	}

	if challenge.ContainerId != "" {
		if err := coreUtils.StopSharedRuntime(challenge, false); err != nil {
			return err
		}
		if err := database.RecordDeployment(challenge, "", challenge.DeploymentType, nil); err != nil {
			return err
		}
		challenge.ContainerId = ""
	}
	if challenge.ImageId != "" {
		if err := coreUtils.CleanupChallengeImage(challenge); err != nil {
			return err
		}
	}
	limits := cr.BuildLimits{
		CPUShares: config.Resources.CPUShares,
		CPUs:      config.Resources.CPUsLimit,
		Memory:    config.Resources.Memory,
		Pids:      config.Resources.PidsLimit,
	}
	// Build the checker first. If it fails, no challenge image is recorded, so
	// the next deploy commits again instead of reusing a challenge without one.
	if err := replaceCheckerImage(challenge, &config, challengeStagingDir, limits, noCache); err != nil {
		return err
	}
	var (
		imageId  string
		buildErr error
		logBytes []byte
	)
	imageId = ""

	challengeTag := utils.EncodeID(challengeName)
	log.Printf("== Server for challenge %s : %s", challengeName, challenge.ServerDeployed)
	if config.Challenge.Env.DockerCompose != "" {

		//  Should add some validation for the compose file
		if cfg.Cfg.UseLocalDockerDaemon(challenge.ServerDeployed) {
			var buff *bytes.Buffer

			buff, buildErr = cr.BuildImagesFromCompose(challengeName, challengeTag, stagedPath, config.Challenge.Env.DockerCompose, noCache)
			if buff != nil {
				logBytes = buff.Bytes()
			} else {
				logBytes = []byte("BuildImagesFromCompose returned nil buffer")
			}
		} else {
			server := cfg.Cfg.AvailableServers[challenge.ServerDeployed]
			logBytes, buildErr = remoteManager.BuildImagesFromComposeRemote(
				challengeName,
				config.Challenge.Env.DockerCompose,
				server,
				noCache,
			)
		}
		// For Docker Compose challenges, ensure ImageId is empty in the database
		if err := database.UpdateChallenge(challenge, map[string]any{"ImageId": ""}); err != nil {
			return fmt.Errorf("error while setting empty ImageId for Docker Compose challenge: %s", err)
		}
	} else {
		if cfg.Cfg.UseLocalDockerDaemon(challenge.ServerDeployed) {
			var buff *bytes.Buffer
			buff, imageId, buildErr = cr.BuildImageFromTarContext(challengeName, challengeTag, stagedPath, config.Challenge.Env.DockerCtx, noCache, limits)
			if buff != nil {
				logBytes = buff.Bytes()
			} else {
				logBytes = []byte("BuildImageFromTarContext returned nil buffer")
			}
		} else {
			server := cfg.Cfg.AvailableServers[challenge.ServerDeployed]
			stagedRemoteChallengePath := filepath.Join(core.BEAST_REMOTE_GLOBAL_DIR, core.BEAST_STAGING_DIR, challengeName)
			remoteStagedPath := filepath.Join(stagedRemoteChallengePath, fmt.Sprintf("%s.tar.gz", challengeName))
			err := remoteManager.ValidateFileRemoteExists(server, stagedRemoteChallengePath)
			if err != nil {
				return fmt.Errorf("error while checking if the challenge is staged on the remote server")
			}
			logBytes, imageId, buildErr = remoteManager.BuildImageFromTarContextRemote(challengeName, challengeTag, challengeName, remoteStagedPath, config.Challenge.Env.DockerCtx, server, limits)
		}
	}
	if err := writeBuildLog(challengeStagingDir, challengeName, logBytes); err != nil {
		return err
	}

	if buildErr != nil {
		log.Error("Error while building image from the tar context of challenge")
		return buildErr
	}
	// Only update imageId for non-Docker Compose challenges
	if config.Challenge.Env.DockerCompose == "" {
		if imageId == "" {
			log.Error("Error while creating image logs written to the logfile")
			return fmt.Errorf("error while getting imageId for the commited challenge")
		}

		if err = database.UpdateChallenge(challenge, map[string]interface{}{"ImageId": imageId}); err != nil {
			return fmt.Errorf("error while writing imageId to database : %s", err)
		}
	}

	log.Infof("Image build for `%s` done", challengeName)

	return nil
}

// writeBuildLog saves build output in the challenge's private staging directory.
func writeBuildLog(stagingDir, prefix string, output []byte) error {
	logsDir := filepath.Join(stagingDir, core.BEAST_CHALLENGE_LOGS_DIR)
	if err := os.MkdirAll(logsDir, 0700); err != nil {
		log.Errorf("Could not create challenge logs directory : %s : %s", logsDir, err)
		return nil
	}
	if output == nil {
		return nil
	}
	if err := os.Chmod(logsDir, 0700); err != nil {
		return fmt.Errorf("secure build log directory: %w", err)
	}
	logFile, err := os.CreateTemp(logsDir, prefix+".*.log")
	if err != nil {
		return fmt.Errorf("create build log: %w", err)
	}
	if _, err := logFile.Write(output); err != nil {
		_ = logFile.Close()
		return fmt.Errorf("write build log: %w", err)
	}
	if err := logFile.Close(); err != nil {
		return fmt.Errorf("close build log: %w", err)
	}
	log.Debug("Logs written to log file for the challenge")
	return nil
}

func deployChallenge(challenge *database.Challenge, config cfg.BeastChallengeConfig) error {
	runtime, err := startRuntime(challenge, &config, "")
	if err != nil {
		return err
	}
	if err := database.RecordDeployment(challenge, runtime.id, runtime.kind, runtime.ports); err != nil {
		return errors.Join(err, runtime.remove())
	}
	return nil
}

// This is the main function which starts the deploy pipeline for a locally
// available challenge, it goes through all the stages of the challenge deployement
// and hanles any error by logging into database if it occurs.
//
// challengeDir corresponds to the directory to be used as a challenge context
// For local challenge deployments this can be any directory.
//
// The pipeline goes through the following stages:
//
//   - stageChallenge - Add the challenge to the staging area for beast creating
//     a tar for the challenge with Dockerfile embedded into the context.
//     This challenge is then present in the staging area($BEAST_HOME/staging/challengeId/)
//     for further steps in the pipeline.
//
// The skipStage flag is a boolean value to skip the staging step for the challenge
// if this flag is true then the deployment to succeed the challenge should already
// be staged.
//
// If you are skipping the stage step make sure that you provide the challenge
// directory as the staged challenge directory, which contains the challenge config.
//
// During the staging steup if any error occurs, then the state of the challenge
// in the database is set to undeployed.
func bootstrapDeployPipeline(challengeDir string, skipStage bool, skipCommit bool, noCache bool) error {
	log.Debug("Loading Beast config")

	// If we are skipping commit step then we are automatically skipping
	// staging step.
	if skipCommit {
		skipStage = true
	}

	challengeName := filepath.Base(challengeDir)
	lock := lifecycleLock(challengeName)
	lock.Lock()
	defer lock.Unlock()
	configFile := filepath.Join(challengeDir, core.CHALLENGE_CONFIG_FILE_NAME)

	config, err := cfg.LoadChallengeConfig(configFile)
	if err != nil {
		log.Errorf("Error while loading beast config for challenge %s : %s", challengeName, err)
		return fmt.Errorf("CONFIG ERROR: %s : %s", challengeName, err)
	}

	if !skipStage {
		err = config.ValidateRequiredFields(challengeDir)
	} else if config.Challenge.Metadata.Type != core.STATIC_CHALLENGE_TYPE_NAME {
		err = config.RestoreRuntime(challengeDir)
	}
	if err != nil {
		return fmt.Errorf("validate challenge %s: %w", challengeName, err)
	}

	// Validate challenge directory name with the name of the challenge
	// provided in the config file for the beast. There should be no
	// conflict in the name.
	if challengeName != config.Challenge.Metadata.Name {
		log.Errorf("Name of the challenge directory(%s) should match the name provided in the config file(%s)",
			challengeName,
			config.Challenge.Metadata.Name)
		return fmt.Errorf("CONFIG ERROR: %s : Inconsistent configuration name and challengeName", challengeName)
	}

	challenge, _, err := database.FindFirstChallengeEntry("name", config.Challenge.Metadata.Name)
	if err != nil {
		log.Errorf("Error while querying challenge %s : %s", config.Challenge.Metadata.Name, err)
		return fmt.Errorf("DB ERROR: %s : %s", challengeName, err)
	}

	if challenge.Instanced && challenge.Status == core.DEPLOY_STATUS["deployed"] {
		return fmt.Errorf("challenge %s is already deployed; use redeploy", challengeName)
	}
	if challenge.ID != 0 && challenge.Instanced != config.Challenge.Metadata.Instanced {
		return fmt.Errorf("cannot change instancing mode for existing challenge %s", challengeName)
	}
	err = UpdateOrCreateChallengeDbEntry(&challenge, config, "")
	if err != nil {
		log.Errorf("An error occured while creating db entry for challenge :: %s", challengeName)
		log.Errorf("Db error : %s", err)
		return fmt.Errorf("DB ERROR: %s : %s", challengeName, err)
	}

	if config.Challenge.Metadata.Type == core.STATIC_CHALLENGE_TYPE_NAME {
		if !skipStage {
			if err := stageChallenge(challengeDir, &config); err != nil {
				return err
			}
		}
		return database.UpdateChallenge(&challenge, map[string]any{"status": core.DEPLOY_STATUS["deployed"]})
	}

	// Look into the database to check if the deploy is already in progress
	// or not, return if a deploy is already in progress or else continue
	// deploying
	if challenge.Status != core.DEPLOY_STATUS["undeployed"] &&
		challenge.Status != core.DEPLOY_STATUS["deployed"] &&
		challenge.Status != "" {
		log.Errorf("Deploy for %s already in progress, wait and check for the status(cur: %s)", challengeName, challenge.Status)
		return fmt.Errorf("PIPELINE START ERROR: %s : Deploy already in progress. Current Status : %s", challengeName, challenge.Status)
	}

	log.Debugf("Starting deploy pipeline for challenge %s", challengeName)

	stagingDir := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, challengeName)
	stagedChallengePath := filepath.Join(stagingDir, fmt.Sprintf("%s.tar.gz", challengeName))
	stagedRemoteChallengePath := filepath.Join(core.BEAST_REMOTE_GLOBAL_DIR, core.BEAST_STAGING_DIR, challengeName, fmt.Sprintf("%s.tar.gz", challengeName))
	if !skipStage {
		database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["staging"]})

		err = stageChallenge(challengeDir, &config)
		if err != nil {
			log.WithFields(log.Fields{
				"DEPLOY_ERROR": "STAGING :: " + challengeName,
			}).Errorf("%s", err)

			database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["undeployed"]})
			return fmt.Errorf("STAGING ERROR: %s : %s", challengeName, err)
		}
		if !cfg.Cfg.UseLocalDockerDaemon(challenge.ServerDeployed) {
			if err := remoteManager.StageChallRemote(cfg.Cfg.AvailableServers[challenge.ServerDeployed], challenge); err != nil {
				database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["undeployed"]})
				return fmt.Errorf("stage challenge on %s: %w", challenge.ServerDeployed, err)
			}
		}
	} else {
		log.Debugf("Checking if challenge already staged")
		if cfg.Cfg.UseLocalDockerDaemon(challenge.ServerDeployed) {
			err = utils.ValidateFileExists(stagedChallengePath)
			if err != nil {
				msg := "Challenge not already in staged(but skipping asked), could not proceed further"
				log.WithFields(log.Fields{
					"DEPLOY_ERROR": "STAGING :: " + challengeName,
				}).Errorf("%s", msg)

				return fmt.Errorf("STAGING ERROR: %s : %s", challengeName, msg)
			}
		} else {
			err = remoteManager.ValidateFileRemoteExists(cfg.Cfg.AvailableServers[challenge.ServerDeployed], stagedRemoteChallengePath)
			if err != nil {
				msg := "Challenge not already in staged(but skipping asked), could not proceed further"
				log.WithFields(log.Fields{
					"DEPLOY_ERROR": "STAGING :: " + challengeName,
				}).Errorf("%s", msg)

				return fmt.Errorf("STAGING ERROR: %s : %s", challengeName, msg)
			}
		}
		log.Infof("SKIPPING STAGING STEP IN THE DEPLOY PIPELINE")
	}

	if !skipCommit {
		database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["committing"]})

		err = commitChallenge(&challenge, config, stagedChallengePath, noCache)
		if err != nil {
			log.WithFields(log.Fields{
				"DEPLOY_ERROR": "COMMIT :: " + challengeName,
			}).Errorf("%s", err)

			database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["undeployed"]})
			return fmt.Errorf("COMMIT ERROR: %s : %s", challengeName, err)
		}

	} else {
		if config.Challenge.Env.DockerCompose == "" && challenge.ImageId == "" {
			database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["undeployed"]})
			return fmt.Errorf("COMMIT ERROR: Cannot skip commit step, no Image ID found for challenge.")
		}
		if config.Challenge.Checker != nil && challenge.CheckerImageId == "" {
			database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["undeployed"]})
			return fmt.Errorf("COMMIT ERROR: Cannot skip commit step, no checker image found for challenge.")
		}
		log.Debugf("Skipping commit phase")
	}

	if challenge.Instanced {
		return database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["deployed"]})
	}

	database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["deploying"]})

	err = deployChallenge(&challenge, config)
	if err != nil {
		log.WithFields(log.Fields{
			"DEPLOY_ERROR": "DEPLOY :: " + challengeName,
		}).Errorf("%s", err)

		database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["undeployed"]})

		return fmt.Errorf("DEPLOY ERROR: %s : %s", challengeName, err)
	}

	log.Infof("CHALLENGE %s DEPLOYED SUCCESSFULLY", challengeName)

	return nil
}

// This is just a decorator function over bootstrapDeployPipeline and generate
// notifications to slack on the basis of the result of the deploy pipeline.
func StartDeployPipeline(challengeDir string, skipStage bool, skipCommit bool, noCache bool) error {
	challengeName := filepath.Base(challengeDir)
	var sendNotificationError error

	err := bootstrapDeployPipeline(challengeDir, skipStage, skipCommit, noCache)
	if err != nil {
		if notificationErr := notify.SendNotification(notify.Error, err.Error()); notificationErr != nil {
			log.Warnf("%s: failure notification could not be sent: %v", challengeName, notificationErr)
		}
		return err
	} else {
		msg := fmt.Sprintf("DEPLOY SUCCESS : %s : Challenge deployment pipeline successful.", challengeName)
		sendNotificationError = notify.SendNotification(notify.Success, msg)
	}

	if sendNotificationError == nil {
		log.Debugf("%s: Notification sent", challengeName)
	}
	return nil
}
