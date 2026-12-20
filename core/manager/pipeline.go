package manager

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sdslabs/beastv4/core"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	coreUtils "github.com/sdslabs/beastv4/core/utils"
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/pkg/notify"
	"github.com/sdslabs/beastv4/pkg/remoteManager"
	"github.com/sdslabs/beastv4/utils"

	"github.com/BurntSushi/toml"
	log "github.com/sirupsen/logrus"
)

const stagedComposeFileName = "docker-compose.yml"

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
	if stagingAbs, err := filepath.Abs(stagingDir); err == nil && contextDir == stagingAbs {
		return fmt.Errorf("cannot stage challenge %s from its own staging directory %s", challengeName, stagingDir)
	}
	if err = utils.CreateIfNotExistDir(stagingDir); err != nil {
		return err
	}

	log.Debugf("Staging challenge to directory : %s", stagingDir)

	challengeConfig := filepath.Join(contextDir, core.CHALLENGE_CONFIG_FILE_NAME)
	log.Debugf("Reading challenge config from : %s", challengeConfig)

	additionalCtx := make(map[string]string)
	stagingCtx := make(map[string]string)
	if config.Challenge.Env.DockerCompose != "" {
		dockerCompose := filepath.Join(challengeDir, config.Challenge.Env.DockerCompose)
		err := utils.ValidateFileExists(dockerCompose)
		if err != nil {
			return err
		}
		additionalCtx[stagedComposeFileName] = dockerCompose
		stagingCtx[stagedComposeFileName] = dockerCompose
		log.Debug("Got docker-compose file from the challenge config")
	} else {
		dockerCtx := config.Challenge.Env.DockerCtx
		if dockerCtx == "" {
			dockerCtx = core.DEFAULT_DOCKER_FILE
		}
		dockerfileCtx := filepath.Join(challengeDir, dockerCtx)
		err := utils.ValidateFileExists(dockerfileCtx)
		if err != nil {
			return err
		}
		stagingCtx[core.DEFAULT_DOCKER_FILE] = dockerfileCtx
		log.Debug("Got dockerfile context from the challenge config")
	}

	// Copy key build definitions to the staging area for inspection/deployment.
	copyAdditionalContextToStaging(stagingCtx, stagingDir)

	log.Debug("Staging static assets")

	rawStaticDir := strings.TrimSpace(config.Challenge.Env.StaticContentDir)
	cleanStaticDir := filepath.Clean(filepath.FromSlash(rawStaticDir))
	subDirsToSkip := []string{filepath.Join(contextDir, core.HIDDEN)}

	if rawStaticDir != "" && cleanStaticDir != "." {
		staticContentDir, err := GetStaticContentDir(challengeConfig, contextDir)
		if err != nil {
			return err
		}
		if err := CopyToStaticContent(challengeName, cleanStaticDir, staticContentDir); err != nil {
			return err
		}
		subDirsToSkip = append(subDirsToSkip, staticContentDir, filepath.Join(contextDir, cleanStaticDir))
	} else {
		if err := stageDeclaredAssets(config.Challenge.Metadata.Assets, contextDir, stagingDir); err != nil {
			return err
		}
	}

	log.Debug("Starting to build Tar file for the challenge to stage")

	err = utils.Tar(contextDir, utils.Gzip, stagingDir, additionalCtx, subDirsToSkip)
	if err != nil {
		return err
	}

	log.Debugf("Copying challenge config to staging directory")
	err = utils.CopyFile(challengeConfig, filepath.Join(stagingDir, core.CHALLENGE_CONFIG_FILE_NAME))
	if err != nil {
		return fmt.Errorf("error while copying challenge config to staging : %s", err)
	}

	log.Debugf("Staging for challenge %s complete", filepath.Base(challengeDir))
	return nil
}

func readStagedComposePorts(stagingDir string) ([]string, error) {
	ports, err := utils.ExtractPortsFromCompose(filepath.Join(stagingDir, stagedComposeFileName))
	if err != nil {
		return nil, fmt.Errorf("read staged Compose ports: %w", err)
	}
	if len(ports) == 0 {
		return nil, fmt.Errorf("staged Compose file does not declare a port variable")
	}
	return ports, nil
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

	err = coreUtils.CleanupChallengeIfExist(config)
	if err != nil {
		log.Errorf("Error while cleaning up the challenge")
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
		// For Docker Compose challenges, ensure ImageId is a unique placeholder in the database
		if err := database.UpdateChallenge(challenge, map[string]any{"ImageId": coreUtils.GetTempImageId(challenge.Name)}); err != nil {
			return fmt.Errorf("error while setting placeholder ImageId for Docker Compose challenge: %s", err)
		}
	} else {
		dockerCtx := config.Challenge.Env.DockerCtx
		if dockerCtx == "" {
			dockerCtx = core.DEFAULT_DOCKER_FILE
		}
		if cfg.Cfg.UseLocalDockerDaemon(challenge.ServerDeployed) {
			var buff *bytes.Buffer
			buff, imageId, buildErr = cr.BuildImageFromTarContext(challengeName, challengeTag, stagedPath, dockerCtx, noCache)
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
			logBytes, imageId, buildErr = remoteManager.BuildImageFromTarContextRemote(challengeName, challengeTag, remoteStagedPath, dockerCtx, server, noCache)
		}
	}
	// Create logs directory for the challenge in staging directory.
	challengeStagingLogsDir := filepath.Join(challengeStagingDir, core.BEAST_CHALLENGE_LOGS_DIR)
	err = utils.CreateIfNotExistDir(challengeStagingLogsDir)
	if err != nil {
		log.Errorf("Could not create challenge logs directory : %s : %s", challengeStagingLogsDir, err)
	} else if logBytes != nil {
		logFilePath := filepath.Join(challengeStagingLogsDir, fmt.Sprintf("%s.%s.log", challengeName, time.Now().Format("20060102150405")))
		logFile, err := os.OpenFile(logFilePath, os.O_WRONLY|os.O_TRUNC|os.O_CREATE, 0755)
		if err != nil {
			log.Errorf("Error while writing logs to file : %s", logFilePath)
			return fmt.Errorf("error logs generated on image build failure could not be written to the logfile")
		}
		defer logFile.Close()

		logFile.Write(logBytes)
		log.Debug("Logs written to log file for the challenge")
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

// Deploy the challenge as a docker container from the image built
// This function first collects the environment variables and
// container config including ports, networks, resource limitations needed to spawn the container,
// then it creates the container and finally the challenge is deployed
//
// This function assumes that you have validated the configuration beforehand, so it won't be
// validated here.
func deployChallenge(challenge *database.Challenge, config cfg.BeastChallengeConfig) error {
	log.Debug("Starting to deploy the challenge")

	challengeName := config.Challenge.Metadata.Name
	stagingDir := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, challengeName)

	host := challenge.ServerDeployed
	if host == "" {
		host = core.LOCALHOST
	}

	if config.Challenge.Env.DockerCompose != "" {
		// currently the first container id returned
		var primaryContainerId string
		var err error

		composeFileName := config.Challenge.Env.DockerCompose

		ports, err := allocateInstancePortsCompose(host, config.Challenge.Env)
		if err != nil {
			return fmt.Errorf("failed to allocate instance ports: %w", err)
		}

		// Non instanced compose challenges are identified by the challenge name (without encoding)
		composeProjectName := utils.ProjectNameNotInstanced(challengeName)
		if cfg.Cfg.UseLocalDockerDaemon(host) {
			primaryContainerId, err = cr.DeployContainerFromCompose(challengeName, composeProjectName, stagingDir, composeFileName, ports)
		} else {
			server := cfg.Cfg.AvailableServers[challenge.ServerDeployed]
			primaryContainerId, err = remoteManager.DeployContainerFromComposeRemote(challengeName, composeProjectName, composeFileName, server, ports)
		}

		if err != nil {
			coreUtils.FreePortsOnHostCompose(host, ports)
			return err
		}

		if err := coreUtils.AssignPortsOnContainerToHostCompose(host, composeProjectName, ports); err != nil {
			if cfg.Cfg.UseLocalDockerDaemon(host) {
				if cleanupErr := cr.ComposePurgeProject(composeProjectName); cleanupErr != nil {
					log.Warnf("failed to cleanup compose project %s after port registration failure: %v", composeProjectName, cleanupErr)
				}
			} else {
				server := cfg.Cfg.AvailableServers[challenge.ServerDeployed]
				if cleanupErr := remoteManager.ComposePurgeProjectRemote(composeProjectName, server); cleanupErr != nil {
					log.Warnf("failed to cleanup remote compose project %s after port registration failure: %v", composeProjectName, cleanupErr)
				}
			}
			coreUtils.FreePortsOnHostCompose(host, ports)
			return fmt.Errorf("error while registering ports for challenge %s: %s", challenge.Name, err)
		}

		containerIdToSave := primaryContainerId
		if containerIdToSave == "" {
			containerIdToSave = coreUtils.GetTempContainerId(challengeName)
		}

		portList := make([]uint32, 0, len(ports))
		for _, p := range ports {
			portList = append(portList, p)
		}
		if err := syncChallengePortsInDB(challenge, portList); err != nil {
			log.Warnf("error while syncing ports in database for challenge %s: %v", challengeName, err)
		}

		// only for backward compatibility
		updates := map[string]any{
			"ContainerId":    containerIdToSave,
			"DeploymentType": core.DEPLOYMENT_TYPES["docker_compose"],
		}
		if challenge.ServerDeployed == "" {
			updates["ServerDeployed"] = host
		}
		if err := database.UpdateChallenge(challenge, updates); err != nil {
			return fmt.Errorf("error while updating Docker Compose challenge metadata: %s", err)
		}
		log.Infof("Challenge %s deployed with docker-compose successfully (primary container: %s)", challengeName, primaryContainerId)
		return nil
	}

	staticMount := make(map[string]string)
	rawStaticDir := strings.TrimSpace(config.Challenge.Env.StaticContentDir)
	cleanStaticDir := filepath.Clean(filepath.FromSlash(rawStaticDir))
	if rawStaticDir != "" && cleanStaticDir != "." && filepath.IsLocal(cleanStaticDir) {
		staticTarget := filepath.Join(core.BEAST_DOCKER_CHALLENGE_DIR, cleanStaticDir)
		if cfg.Cfg.UseLocalDockerDaemon(challenge.ServerDeployed) {
			relativePath := filepath.Join(core.BEAST_STAGING_DIR, challengeName, cleanStaticDir)
			files, err := os.ReadDir(filepath.Join(core.BEAST_GLOBAL_DIR, relativePath))
			if err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("read staged static assets: %w", err)
			}
			if len(files) > 0 {
				staticMount[filepath.Join(core.BEAST_MOUNT_DIR, relativePath)] = staticTarget
			}
		} else {
			staticMountDir := filepath.Join(core.BEAST_REMOTE_GLOBAL_DIR, core.BEAST_STAGING_DIR, challengeName, cleanStaticDir)
			staticMount[staticMountDir] = staticTarget
		}
	}
	log.Debugf("Static mount config for deploy : %s", staticMount)

	var containerEnv []string
	var containerNetwork string

	for _, env := range config.Challenge.Env.EnvironmentVars {
		containerEnv = append(containerEnv, fmt.Sprintf("%s=%s", env.Key, resolveChallengeEnvValue(challengeName, env.Value)))
	}

	log.Debugf("Container config for challenge %s are: CPU(%d), Memory(%d), PidsLimit(%d)",
		config.Challenge.Metadata.Name,
		config.Resources.CPUShares,
		config.Resources.Memory,
		config.Resources.PidsLimit,
	)

	ports, err := allocateInstancePorts(host, config.Challenge.Env)
	if err != nil {
		return fmt.Errorf("failed to allocate instance ports: %s", err.Error())
	}

	portMapping := make([]cr.PortMapping, len(config.Challenge.Env.Ports))
	for i, hostPort := range ports {
		portMapping[i] = cr.PortMapping{
			HostPort:      hostPort,
			ContainerPort: config.Challenge.Env.Ports[i],
		}
	}

	// Non instanced non compose challenges are managed by the containerID
	containerConfig := cr.CreateContainerConfig{
		PortMapping:      portMapping,
		MountsMap:        staticMount,
		ImageId:          challenge.ImageId,
		ContainerName:    utils.ProjectNameNotInstanced(config.Challenge.Metadata.Name),
		ChallengeName:    challengeName,
		ContainerEnv:     containerEnv,
		ContainerNetwork: containerNetwork,
		Traffic:          config.Challenge.Env.TrafficType(),
		CPUShares:        config.Resources.CPUShares,
		CPUsLimit:        config.Resources.CPUsLimit,
		Memory:           config.Resources.Memory,
		PidsLimit:        config.Resources.PidsLimit,
	}
	var containerId string
	if cfg.Cfg.UseLocalDockerDaemon(host) {
		containerId, err = cr.CreateContainerFromImage(&containerConfig)
	} else {
		containerId, err = remoteManager.CreateContainerFromImageRemote(containerConfig, cfg.Cfg.AvailableServers[host])
	}

	if err != nil {
		coreUtils.FreePortsOnHost(host, ports)
		return fmt.Errorf("error while creating container for challenge %s: %s", challenge.Name, err.Error())
	}

	if err := coreUtils.AssignPortsOnContainerToHost(host, containerId, ports); err != nil {
		if cfg.Cfg.UseLocalDockerDaemon(host) {
			if cleanupErr := cr.StopAndRemoveContainer(containerId); cleanupErr != nil {
				log.Warnf("failed to cleanup container %s after port registration failure: %v", containerId, cleanupErr)
			}
		} else {
			if cleanupErr := remoteManager.StopAndRemoveContainerRemote(containerId, cfg.Cfg.AvailableServers[host]); cleanupErr != nil {
				log.Warnf("failed to cleanup remote container %s after port registration failure: %v", containerId, cleanupErr)
			}
		}
		coreUtils.FreePortsOnHost(host, ports)
		return fmt.Errorf("error while registering ports for challenge %s: %s", challenge.Name, err)
	}

	if err := syncChallengePortsInDB(challenge, ports); err != nil {
		log.Warnf("error while syncing ports in database for challenge %s: %v", challengeName, err)
	}

	updates := map[string]any{
		"ContainerId":    containerId,
		"DeploymentType": core.DEPLOYMENT_TYPES["standard_docker"],
	}
	if challenge.ServerDeployed == "" {
		updates["ServerDeployed"] = host
	}
	if err = database.UpdateChallenge(challenge, updates); err != nil {
		return fmt.Errorf("error while saving containerId to database : %s", err)
	}
	return nil
}

func syncChallengePortsInDB(challenge *database.Challenge, ports []uint32) error {
	if challenge == nil || challenge.ID == 0 {
		return nil
	}
	if err := database.UpdatePorts(challenge); err != nil {
		return err
	}
	for _, port := range ports {
		entry := database.Port{
			ChallengeID: challenge.ID,
			PortNo:      port,
		}
		gotPort, err := database.PortEntryGetOrCreate(&entry)
		if err != nil {
			return err
		}
		if gotPort.ChallengeID != challenge.ID {
			return fmt.Errorf("port %d is already in use by another challenge", gotPort.PortNo)
		}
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
//     a tar archive of the challenge build context.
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
	configFile := filepath.Join(challengeDir, core.CHALLENGE_CONFIG_FILE_NAME)

	var config cfg.BeastChallengeConfig
	_, err := toml.DecodeFile(configFile, &config)
	if err != nil {
		log.Errorf("Error while loading beast config for challenge %s : %s", challengeName, err)
		return fmt.Errorf("CONFIG ERROR: %s : %s", challengeName, err)
	}

	if !skipStage {
		err = config.ValidateRequiredFields(challengeDir)
		if err != nil {
			return fmt.Errorf("an error occured while validating the config file : %s, cannot continue with pipeline", err)
		}
	} else {
		config.Resources.ValidateRequiredFields()
		if config.Challenge.Env.DockerCompose != "" {
			ports, err := readStagedComposePorts(challengeDir)
			if err != nil {
				return err
			}
			config.Challenge.Env.PortVariables = ports
		}
	}

	// Validate challenge directory name with the name of the challenge
	// provided in the config file for the beast. There should be no
	// conflict in the name.
	if err := utils.ValidateChallengeName(config.Challenge.Metadata.Name); err != nil {
		return fmt.Errorf("CONFIG ERROR: %s : %w", challengeName, err)
	}
	if challengeName != config.Challenge.Metadata.Name {
		log.Errorf("Name of the challenge directory(%s) should match the name provided in the config file(%s)",
			challengeName,
			config.Challenge.Metadata.Name)
		return fmt.Errorf("CONFIG ERROR: %s : Inconsistent configuration name and challengeName", challengeName)
	}

	challenge, err := database.QueryFirstChallengeEntry("name", config.Challenge.Metadata.Name)
	if err != nil {
		log.Errorf("Error while querying challenge %s : %s", config.Challenge.Metadata.Name, err)
		return fmt.Errorf("DB ERROR: %s : %s", challengeName, err)
	}

	// Using the challenge dir we got, update the database entries for the challenge.
	err = UpdateOrCreateChallengeDbEntry(&challenge, config, "")
	if err != nil {
		log.Errorf("An error occured while creating db entry for challenge :: %s", challengeName)
		log.Errorf("Db error : %s", err)
		return fmt.Errorf("DB ERROR: %s : %s", challengeName, err)
	}

	// Check if the challenge type is static, if it is traditional deploy pipeline would not
	// follow, rather we would follow a static challenge deploy pipeline.
	if config.Challenge.Metadata.Type == core.STATIC_CHALLENGE_TYPE_NAME {
		if !skipStage {
			// Deploy pipeline for static challenge will follow.
			log.Infof("Deploy static challenge request.")
			if err := DeployStaticChallenge(&config, &challenge, challengeDir); err != nil {
				database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["undeployed"]})
				return fmt.Errorf("STATIC DEPLOY ERROR: %s : %w", challengeName, err)
			}
		} else {
			if err := database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["deployed"]}); err != nil {
				database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["undeployed"]})
				return fmt.Errorf("STATIC DEPLOY ERROR: %s : %w", challengeName, err)
			}
		}
		return nil
	}

	// Look into the database to check if the deploy is already in progress
	// or not, return if a deploy is already in progress or else continue
	// deploying
	if challenge.Status != core.DEPLOY_STATUS["undeployed"] &&
		challenge.Status != core.DEPLOY_STATUS["deployed"] &&
		challenge.Status != core.DEPLOY_STATUS["queued"] &&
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
		if challenge.ImageId == "" {
			database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["undeployed"]})
			return fmt.Errorf("COMMIT ERROR: Cannot skip commit step, no Image ID found for challenge.")
		}
		log.Debugf("Skipping commit phase")
	}

	if challenge.Instanced {
		database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["deployed"]})
		log.Infof("Challenge %s is instanced, skipping deploy stage", challengeName)
		return nil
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

	database.UpdateChallenge(&challenge, map[string]interface{}{"status": core.DEPLOY_STATUS["deployed"]})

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
		sendNotificationError = notify.SendNotification(notify.Error, err.Error())
	} else {
		msg := fmt.Sprintf("DEPLOY SUCCESS : %s : Challenge deployment pipeline successful.", challengeName)
		sendNotificationError = notify.SendNotification(notify.Success, msg)
	}

	if sendNotificationError == nil {
		log.Debugf("%s: Notification sent", challengeName)
	}
	if err != nil {
		log.Error(err)
	}
	return err
}
