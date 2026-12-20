package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/utils"

	log "github.com/sirupsen/logrus"
)

// This is the beast challenge config file structure
// any other field specified in the file other than this structure
// will be ignored.
//
// Take a look at template beast.toml file in templates package
// to see how to specify the file and what all fields are available.
type BeastChallengeConfig struct {
	Challenge   Challenge `toml:"challenge"`
	Author      Author    `toml:"author"`
	Resources   Resources `toml:"resource"`
	Maintainers []Author  `toml:"maintainer"`
}

func (config *BeastChallengeConfig) PopulateDefaultValues() {
	config.Author.PopulateAuthor()
	config.Challenge.Metadata.PopulateChallengeMetadata()
	config.Challenge.Env.PopulateChallengeEnv()
}

func (Author *Author) PopulateAuthor() {
	Author.Name = "AuthorName"
	Author.Email = "AuthorMail"
	Author.SSHKey = "AuthorPubKey"
}

func (Metadata *ChallengeMetadata) PopulateChallengeMetadata() {
	Metadata.Name = "ChallengeName"
	Metadata.Type = "ChallengeType"
	Metadata.DynamicFlag = false
	Metadata.Flag = "ChallengeFlag"
	Metadata.Assets = []string{}
	Metadata.Tags = []string{}
	Metadata.PreReqs = []string{}
	Metadata.AdditionalLinks = []string{}
}

func (Env *ChallengeEnv) PopulateChallengeEnv() {
	Env.Ports = []uint32{}
	Env.StaticContentDir = ""
	Env.DockerCtx = core.DEFAULT_DOCKER_FILE
}

func (config *BeastChallengeConfig) ValidateRequiredFields(challdir string) error {
	log.Debugf("Validating BeastChallengeConfig required fields")
	err := config.Challenge.ValidateRequiredFields(challdir)
	if err != nil {
		log.Debugf("Error while validating `Challenge` required fields : %s", err.Error())
		return err
	}

	err = config.Author.ValidateRequiredFields()
	if err != nil {
		log.Debugf("Error while validating `Author`'s required fields : %s", err.Error())
		return err
	}

	config.Resources.ValidateRequiredFields()

	for i := range config.Maintainers {
		err = config.Maintainers[i].ValidateRequiredFields()
		if err != nil {
			log.Debugf("Error while validating `Maintainer`'s required fields : %s", err.Error())
			return err
		}
	}

	log.Debugf("BeastChallengeConfig required fields validated")
	return nil
}

// This structure contains information related to challenge,
// Challenge Metadata
//
// * ChallengeEnv - Challenge environment configuration variables
// * ChallengeMetadata - Challenge Metadata configuration variables
type Challenge struct {
	Metadata ChallengeMetadata `toml:"metadata"`
	Env      ChallengeEnv      `toml:"env"`
}

func (config *Challenge) validateAssets(challdir string) error {
	assetRoot := challdir
	staticDir := strings.TrimSpace(config.Env.StaticContentDir)
	if staticDir != "" {
		if filepath.IsAbs(staticDir) {
			return fmt.Errorf("static content directory path should be relative to challenge directory root")
		}
		resolvedDir, err := utils.ResolvePathWithin(challdir, filepath.Clean(filepath.FromSlash(staticDir)))
		if err != nil {
			return fmt.Errorf("invalid static_dir %q: %w", config.Env.StaticContentDir, err)
		}
		if err := utils.ValidateDirExists(resolvedDir); err != nil {
			return err
		}
		assetRoot = resolvedDir
	}

	for _, asset := range utils.CleanStringSlice(config.Metadata.Assets) {
		cleanAsset := filepath.Clean(filepath.FromSlash(asset))
		resolvedAsset, err := utils.ResolvePathWithin(assetRoot, cleanAsset)
		if err != nil {
			return fmt.Errorf("invalid asset %q in static_dir %q: %w", asset, config.Env.StaticContentDir, err)
		}
		if err := utils.ValidateFileExists(resolvedAsset); err != nil {
			return fmt.Errorf("declared asset %q not found in static_dir %q: %w", asset, config.Env.StaticContentDir, err)
		}
	}
	return nil
}

func (config *Challenge) ValidateRequiredFields(challdir string) error {
	err, staticChall := config.Metadata.ValidateRequiredFields()
	if err != nil {
		log.Debugf("Error while validating `ChallengeMetadata`'s required fields : %s", err.Error())
		return err
	}

	if err := config.validateAssets(challdir); err != nil {
		log.Debugf("Error while validating challenge static_dir/assets : %s", err.Error())
		return err
	}

	if staticChall {
		log.Debugf("Challenge provided is a static challenge.")
		return nil
	}

	err = config.Env.ValidateRequiredFields(config.Metadata.Type, challdir)
	if err != nil {
		log.Debugf("Error while validating `ChallengeEnv`'s required fields : %s", err.Error())
		return err
	}

	if config.Metadata.IsInstanced() && config.Env.DockerCompose != "" {
		err = config.Env.ValidateInstancedComposeSSHContract(challdir)
		if err != nil {
			log.Debugf("Error while validating instanced Docker Compose SSH contract : %s", err.Error())
			return err
		}
	}

	return nil
}

// This contains challenge meta data
//
// ```toml
// # Required Fields
// flag = "" # Flag for the challenge
// name = "" # Name of the challenge
// type = "" # Type of the challenge, one of - static, service, bare, web
// description = "" # Descritption for the challenge.
//
// # Optional fields.
// tags = ["", ""] # Tags that the challenge might belong to, used to do bulk query and handling eg. binary, misc etc.
// hints = ["", ""]
// ```
type ChallengeMetadata struct {
	Flag        string   `toml:"flag"`
	Name        string   `toml:"name"`
	Type        string   `toml:"type"`
	Tags        []string `toml:"tags"`
	Description string   `toml:"description"`
	Hints       []struct {
		Text   string `toml:"text"`
		Points uint   `toml:"points"`
	} `toml:"hints"`
	MaxAttemptLimit    int      `toml:"maxAttemptLimit"`
	PreReqs            []string `toml:"preReqs"`
	DynamicFlag        bool     `toml:"dynamicFlag"`
	Points             uint     `toml:"points"`
	MaxPoints          uint     `toml:"maxPoints"`
	MinPoints          uint     `toml:"minPoints"`
	Assets             []string `toml:"assets"`
	AdditionalLinks    []string `toml:"additionalLinks"`
	Difficulty         string   `toml:"difficulty"`
	Instanced          bool     `toml:"instanced"`
	InstanceExpiration int64    `toml:"instance_expiration"`
}

func (config *ChallengeMetadata) IsInstanced() bool {
	return config.Instanced
}

func (config *ChallengeMetadata) GetInstanceExpiration() int64 {
	if config.InstanceExpiration > 0 {
		return config.InstanceExpiration
	}
	if Cfg != nil && Cfg.InstanceConfig.DefaultExpiration > 0 {
		return Cfg.InstanceConfig.DefaultExpiration
	}
	return 300
}

// In this validation returned boolean value represents if the challenge type is
// static or not.
func (config *ChallengeMetadata) ValidateRequiredFields() (error, bool) {
	if err := utils.ValidateChallengeName(config.Name); err != nil {
		return fmt.Errorf("invalid challenge name: %w", err), false
	}
	if config.Flag == "" && !config.DynamicFlag {
		return fmt.Errorf("name and flag required for the challenge"), false
	}

	// Checks if fail solve limit is provided and is greater than 0
	if config.MaxAttemptLimit < 0 {
		return fmt.Errorf("fail solve limit must be greater than equal to 0"), false
	} else if config.MaxAttemptLimit == 0 {
		// sets default value to -1 so it means that there is no limit.
		log.Warn("MaxAttemptLimit is set to 0, defaulting to no limit for attempts")
		config.MaxAttemptLimit = -1
	}

	// Check if the config type is static here and if it is
	// then return an indication for that, so that caller knows if it need
	// to check a valid environment or not.
	challengeTypes := GetAvailableChallengeTypes()
	for i := range challengeTypes {
		if challengeTypes[i] == config.Type {
			if config.Type == core.STATIC_CHALLENGE_TYPE_NAME {
				// Challenge is a standalone static challenge
				// No need to validate environment, since we don't need that.
				return nil, true
			}

			return nil, false
		}
	}

	return fmt.Errorf("not a valid challenge type : %s", config.Type), false
}

// This contains challenge specific properties which includes the following toml fields
//
// ```toml
// # Ports to expose from the container for non-compose challenges.
// ports = [0, 0]
//
// # A directory containing any of the static assets for the challenge, exposed by beast static endpoint.
// static_dir = ""
//
// # Relative path to the challenge Dockerfile.
// docker_context = ""
//
// # Relative path to the challenge Docker Compose file.
// docker_compose = ""
//
// # Environment variables that can be used in the application code.
// [[var]]
//
//	key = ""
//	value = ""
//
// Type of traffic to expose through the port mapping provided.
// traffic = "udp" / "tcp"
// ```
type ChallengeEnv struct {
	Ports            []uint32         `toml:"ports"`
	PortVariables    []string         `toml:"-"`
	StaticContentDir string           `toml:"static_dir"`
	DockerCtx        string           `toml:"docker_context"`
	DockerCompose    string           `toml:"docker_compose"`
	EnvironmentVars  []EnvironmentVar `toml:"var"`
	Traffic          string           `toml:"traffic"`
}

func (config *ChallengeEnv) TrafficType() cr.TrafficType {
	if config.Traffic == "" {
		return cr.DefaultTraffic
	}
	return cr.TrafficType(config.Traffic)
}

// GetDefaultPort returns the default port used by the challenge from the challenge environment
// configuration.
func (config *ChallengeEnv) GetDefaultPort() uint32 {
	ports := config.Ports
	if len(ports) == 0 {
		return 0
	}

	return ports[0]
}

// ValidateRequiredFields validates required fields for the Challenge environment configuration.
// Non-static challenges must provide either a Dockerfile (via docker_context or Dockerfile in
// the challenge directory) or a docker_compose file.
func (config *ChallengeEnv) ValidateRequiredFields(challType string, challdir string) error {
	if staticDir := strings.TrimSpace(config.StaticContentDir); staticDir != "" {
		if filepath.IsAbs(staticDir) {
			return fmt.Errorf("static content directory path should be relative to challenge directory root")
		}
		resolvedDir, err := utils.ResolvePathWithin(challdir, filepath.Clean(filepath.FromSlash(staticDir)))
		if err != nil {
			return fmt.Errorf("invalid static_dir %q: %w", config.StaticContentDir, err)
		}
		if err := utils.ValidateDirExists(resolvedDir); err != nil {
			return err
		}
	}

	if config.DockerCompose != "" {
		if filepath.IsAbs(config.DockerCompose) {
			return fmt.Errorf("docker_compose path should be relative to challenge directory root")
		}
		composePath, err := utils.ResolvePathWithin(challdir, config.DockerCompose)
		if err != nil {
			return fmt.Errorf("invalid docker_compose path %q: %w", config.DockerCompose, err)
		}
		if err := utils.ValidateFileExists(composePath); err != nil {
			return fmt.Errorf("docker_compose file does not exist: %s", config.DockerCompose)
		}

		if config.DockerCtx != "" {
			log.Warn("docker_context will be ignored when docker_compose is specified")
		}

		if err := config.ExtractPortsCompose(challdir); err != nil {
			return err
		}
		return nil
	}

	if err := config.ExtractPorts(); err != nil {
		return err
	}

	if config.DockerCtx == "" {
		defaultDockerfile := filepath.Join(challdir, core.DEFAULT_DOCKER_FILE)
		if err := utils.ValidateFileExists(defaultDockerfile); err != nil {
			return fmt.Errorf("either docker_context (or a %s in challenge root) or docker_compose must be provided", core.DEFAULT_DOCKER_FILE)
		}
		config.DockerCtx = core.DEFAULT_DOCKER_FILE
	} else {
		if filepath.IsAbs(config.DockerCtx) {
			return fmt.Errorf("docker_context path should be relative to challenge directory root")
		}
		dockerfilePath, err := utils.ResolvePathWithin(challdir, config.DockerCtx)
		if err != nil {
			return fmt.Errorf("invalid docker_context path %q: %w", config.DockerCtx, err)
		}
		if err := utils.ValidateFileExists(dockerfilePath); err != nil {
			return fmt.Errorf("docker_context file does not exist: %s", config.DockerCtx)
		}
	}

	for _, env := range config.EnvironmentVars {
		if env.Key == "" {
			return fmt.Errorf("environment variable key cannot be empty")
		}
	}

	if config.Traffic != "" && !cr.IsValidTrafficType(config.Traffic) {
		return fmt.Errorf("not a valid traffic type provided, required (%v), got %s", cr.GetValidTrafficTypes(), config.Traffic)
	}

	return nil
}

func (config *ChallengeEnv) ExtractPorts() error {
	if config.DockerCompose == "" {
		if len(config.Ports) == 0 {
			return errors.New("some port is required to be specified by the challenge")
		}
		if len(config.Ports) > int(core.MAX_PORT_PER_CHALL) {
			return fmt.Errorf("max ports allowed for challenge : %d given : %d", core.MAX_PORT_PER_CHALL, len(config.Ports))
		}
		seen := make(map[uint32]bool)
		for _, port := range config.Ports {
			if port == 0 || port > 65535 || seen[port] {
				return fmt.Errorf("invalid or duplicate container port %d", port)
			}
			seen[port] = true
		}
	}

	return nil
}

func (config *ChallengeEnv) ExtractPortsCompose(challdir string) error {
	if config.DockerCompose != "" {
		portVariables, err := utils.ExtractPortsFromCompose(filepath.Join(challdir, config.DockerCompose))
		if err != nil {
			log.Warnf("failed to extract port variables from compose file with the following error : %s", err.Error())
		}
		if len(portVariables) == 0 {
			return errors.New("some port is required to be specified by the challenge")
		}

		if len(portVariables) > int(core.MAX_PORT_PER_CHALL) {
			return fmt.Errorf("too many Compose ports: %d", len(portVariables))
		}
		config.PortVariables = portVariables
	}

	return nil
}

func (config *ChallengeEnv) ValidateInstancedComposeSSHContract(challdir string) error {
	if config.DockerCompose == "" {
		return nil
	}
	if len(config.PortVariables) == 0 {
		return errors.New("no port variables found in docker_compose for instanced SSH challenge")
	}
	return utils.ValidateInstancedComposeSSHContract(
		filepath.Join(challdir, config.DockerCompose),
		config.PortVariables[0],
		core.HYDRA_NETWORK_NAME,
		core.SSH_CONTAINER_COMPOSE,
		core.SSH_PORT,
	)
}

// Metadata related to author of the challenge, this structure includes
//
//   - Name - Name of the author of the challenge
//   - Email - Email of the author
//   - SSHKey - Public SSH key for the challenge author, to give the access
//     to the challenge container.
//
// ```toml
// # Optional fields
// name = ""
//
// # Required Fields
// email = ""
// ssh_key = "" # Public ssh Key of the author.
// ```
type Author struct {
	Name   string `toml:"name"`
	Email  string `toml:"email"`
	SSHKey string `toml:"ssh_key"`
}

func (config *Author) ValidateRequiredFields() error {
	config.Email = strings.TrimSpace(config.Email)
	config.SSHKey = strings.TrimSpace(config.SSHKey)

	if config.Email == "" || config.SSHKey == "" {
		return errors.New("Challenge `email` and `ssh_key` are required")
	}

	if err := utils.ValidateEmail(config.Email); err != nil {
		return fmt.Errorf("invalid challenge author email: %w", err)
	}

	if err := utils.ValidateSSHPublicKey(config.SSHKey); err != nil {
		return fmt.Errorf("invalid challenge author ssh_key: %w", err)
	}

	if config.Name == "" {
		config.Name = core.DEFAULT_AUTHOR_NAME
	}

	return nil
}

type EnvironmentVar struct {
	Key   string `toml:"key"`
	Value string `toml:"value"`
}

type Resources struct {
	CPUShares int64   `toml:"cpu_shares"`
	Memory    int64   `toml:"memory_limit"`
	PidsLimit int64   `toml:"pids_limit"`
	CPUsLimit float32 `toml:"cpuslimit"`
}

func (config *Resources) ValidateRequiredFields() {
	if config.CPUShares <= 0 {
		log.Debug("CPU shares not provided in configuration, using default.")
		config.CPUShares = Cfg.CPUShares
	}

	if config.Memory <= 0 {
		log.Debug("Memory Limit not provided in configuration, using default.")
		config.Memory = Cfg.Memory
	}

	if config.PidsLimit <= 0 {
		log.Debug("Pids Limit not provided in configuration, using default.")
		config.PidsLimit = Cfg.PidsLimit
	}

	if config.CPUsLimit <= 0 {
		log.Debug("CPUsLimit not provided in configuration, using default.")
		config.CPUsLimit = Cfg.CPUsLimit
	}
}
