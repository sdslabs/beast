package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/utils"

	log "github.com/sirupsen/logrus"
)

var challengeNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
var environmentKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func IsValidChallengeName(name string) bool {
	return challengeNamePattern.MatchString(name)
}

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
	Author.Name = "Author Name"
	Author.Email = "author@example.com"
}

func (Metadata *ChallengeMetadata) PopulateChallengeMetadata() {
	Metadata.Name = "challenge-name"
	Metadata.Type = core.STATIC_CHALLENGE_TYPE_NAME
	Metadata.DynamicFlag = false
	Metadata.Flag = "flag{replace-me}"
	Metadata.Difficulty = "medium"
	Metadata.Points = 100
}

func (Env *ChallengeEnv) PopulateChallengeEnv() {

	Env.Ports = []uint32{}

	Env.StaticContentDir = core.PUBLIC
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

	if err = config.Resources.ValidateRequiredFields(); err != nil {
		return err
	}
	if config.Challenge.Env.DockerCompose != "" {
		composePath, err := utils.ResolvePathWithin(challdir, config.Challenge.Env.DockerCompose)
		if err != nil {
			return err
		}
		validateResources := utils.ValidateComposeResources
		if config.Challenge.Checker != nil {
			validateResources = utils.ValidateCheckerComposeResources
		}
		if err := validateResources(composePath, config.Resources.Memory, config.Resources.PidsLimit, config.Resources.CPUsLimit); err != nil {
			return fmt.Errorf("validate Compose resources: %w", err)
		}
	}

	for _, maintainer := range config.Maintainers {
		err = maintainer.ValidateRequiredFields()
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
	Checker  *ChallengeChecker `toml:"checker"`
}

const (
	defaultCheckerTimeout = 30
	maxCheckerTimeout     = 120
)

// ChallengeChecker enables SSH access and a checker image for an instanced challenge.
type ChallengeChecker struct {
	Timeout  int  `toml:"timeout"`
	SharePID bool `toml:"share_pid"` // Lets the checker see the instance's processes.
	Sudo     bool `toml:"sudo"`      // Lets players gain root with sudo in the instance.
}

func (config *ChallengeChecker) TimeoutSeconds() int {
	if config.Timeout == 0 {
		return defaultCheckerTimeout
	}
	return config.Timeout
}

// prepareChecker applies what a checker changes about the environment. It runs
// both when validating a challenge and when restoring one for a spawn, so the
// two always agree.
func (config *Challenge) prepareChecker() {
	config.Env.checker = config.Checker
	if config.Checker != nil && config.Env.DockerCompose == "" && config.Env.DefaultPort == 0 {
		config.Env.DefaultPort = core.SSH_PORT
	}
}

func (config *Challenge) validateChecker(challdir string) error {
	if config.Checker == nil {
		return nil
	}
	if !config.Metadata.Instanced {
		return errors.New("challenge.checker requires instanced = true")
	}
	// The checker is staged and extracted next to a directory named after the challenge.
	if config.Metadata.Name == core.SAD_CHECKER_DIR {
		return fmt.Errorf("a challenge with a checker cannot be named %q", core.SAD_CHECKER_DIR)
	}
	if config.Checker.Timeout < 0 || config.Checker.Timeout > maxCheckerTimeout {
		return fmt.Errorf("challenge.checker.timeout must be between 1 and %d seconds", maxCheckerTimeout)
	}
	if config.Env.TrafficType() != cr.TCPTraffic {
		return errors.New("challenge.checker requires tcp traffic for SSH")
	}
	if config.Env.DockerCompose == "" {
		if !slices.Contains(config.Env.Ports, core.SSH_PORT) {
			return fmt.Errorf("challenge.checker requires port %d in challenge.env.ports", core.SSH_PORT)
		}
		if config.Env.DefaultPort != core.SSH_PORT {
			return fmt.Errorf("challenge.checker requires default_port = %d", core.SSH_PORT)
		}
	}
	if err := validateChallengeDir(challdir, core.SAD_CHECKER_DIR, "checker directory"); err != nil {
		return err
	}
	for _, name := range []string{core.DEFAULT_DOCKER_FILE, core.SAD_CHECK_SCRIPT} {
		if err := validateChallengeFile(challdir, filepath.Join(core.SAD_CHECKER_DIR, name), "checker file"); err != nil {
			return err
		}
	}
	return config.validateCheckerNotPublished(challdir)
}

// validateCheckerNotPublished stops a challenge from handing its checker to
// players as a downloadable asset.
func (config *Challenge) validateCheckerNotPublished(challdir string) error {
	checkerDir, err := utils.ResolvePathWithin(challdir, core.SAD_CHECKER_DIR)
	if err != nil {
		return err
	}
	staticDir := config.Env.StaticContentDir
	if staticDir == "" {
		staticDir = "."
	}
	for _, asset := range config.Metadata.Assets {
		path, err := utils.ResolvePathWithin(challdir, filepath.Join(staticDir, asset))
		if err != nil {
			return fmt.Errorf("invalid challenge asset %q: %w", asset, err)
		}
		if strings.HasPrefix(path, checkerDir+string(filepath.Separator)) {
			return fmt.Errorf("asset %q would publish the checker", asset)
		}
	}
	return nil
}

func (config *Challenge) ValidateRequiredFields(challdir string) error {
	err, staticChall := config.Metadata.ValidateRequiredFields()
	if err != nil {
		log.Debugf("Error while validating `ChallengeMetadata`'s required fields : %s", err.Error())
		return err
	} else if staticChall {
		if config.Checker != nil {
			return errors.New("static challenges cannot have a checker")
		}
		if config.Metadata.Instanced {
			return errors.New("static challenges cannot be instanced")
		}
		if config.Env.StaticContentDir != "" {
			if err := validateChallengeDir(challdir, config.Env.StaticContentDir, "static_dir"); err != nil {
				return err
			}
		}
		return config.Metadata.ValidateAssets(challdir, config.Env.StaticContentDir)
	}

	config.prepareChecker()
	err = config.Env.ValidateRequiredFields(config.Metadata.Type, challdir)
	if err != nil {
		log.Debugf("Error while validating `ChallengeEnv`'s required fields : %s", err.Error())
		return err
	}
	if err := config.Metadata.ValidateAssets(challdir, config.Env.StaticContentDir); err != nil {
		return err
	}
	return config.validateChecker(challdir)
}

// This contains challenge meta data
//
// ```toml
// # Required Fields
// flag = "" # Flag for the challenge
// name = "" # Name of the challenge
// type = "" # Type of the challenge, one of - Get available types from /api/info/types/available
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
	if config.Name == "" || (config.Flag == "" && !config.DynamicFlag) {
		return fmt.Errorf("name and flag required for the challenge"), false
	}
	if !IsValidChallengeName(config.Name) {
		return fmt.Errorf("challenge name must match %s", challengeNamePattern.String()), false
	}
	if config.MaxPoints > 0 && config.MinPoints > config.MaxPoints {
		return fmt.Errorf("minPoints cannot exceed maxPoints"), false
	}
	if config.MaxPoints == 0 && config.Points > 0 && config.MinPoints > config.Points {
		return fmt.Errorf("minPoints cannot exceed points when maxPoints is omitted"), false
	}
	if config.MaxPoints > 0 && config.Points > config.MaxPoints {
		return fmt.Errorf("points cannot exceed maxPoints"), false
	}
	for _, prerequisite := range config.PreReqs {
		if !challengeNamePattern.MatchString(prerequisite) {
			return fmt.Errorf("invalid prerequisite challenge name %q", prerequisite), false
		}
	}
	for _, link := range config.AdditionalLinks {
		parsed, err := url.ParseRequestURI(link)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
			return fmt.Errorf("invalid additional link %q", link), false
		}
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

func (config *ChallengeMetadata) ValidateAssets(challengeDir, staticContentDir string) error {
	if len(config.Assets) == 0 {
		return nil
	}
	if staticContentDir == "" {
		staticContentDir = "."
	}
	staticRoot, err := utils.ResolvePathWithin(challengeDir, staticContentDir)
	if err != nil {
		return fmt.Errorf("invalid static asset root: %w", err)
	}
	for _, asset := range config.Assets {
		if !fs.ValidPath(asset) || asset == "." || strings.Contains(asset, core.DELIMITER) || strings.Contains(asset, `\`) {
			return fmt.Errorf("invalid asset path %q: non-canonical or escapes root", asset)
		}
		assetPath, err := utils.ResolvePathWithin(staticRoot, asset)
		if err != nil {
			return fmt.Errorf("invalid challenge asset %q: %w", asset, err)
		}
		if err := utils.ValidateFileExists(assetPath); err != nil {
			return fmt.Errorf("invalid challenge asset %q: %w", asset, err)
		}
	}
	return nil
}

type ChallengeEnv struct {
	Ports            []uint32         `toml:"ports"`
	DefaultPort      uint32           `toml:"default_port"`
	PortVariables    []string         `toml:"-"`
	DefaultPortVar   string           `toml:"default_port_var"`
	StaticContentDir string           `toml:"static_dir"`
	DockerCtx        string           `toml:"docker_context"`
	DockerCompose    string           `toml:"docker_compose"`
	EnvironmentVars  []EnvironmentVar `toml:"var"`
	Traffic          string           `toml:"traffic"`

	// checker selects the Compose rules for checker challenges. It is copied
	// from [challenge.checker]; left unset, the stricter ordinary rules apply.
	checker *ChallengeChecker
}

func (config *ChallengeEnv) TrafficType() cr.TrafficType {
	if config.Traffic == "" {
		return cr.DefaultTraffic
	}
	return cr.TrafficType(config.Traffic)
}

// RestoreRuntime reloads defaults and derived ports from a validated stage
// without requiring the worker's build context on the controller.
func (config *BeastChallengeConfig) RestoreRuntime(dir string) error {
	if err := config.Resources.ValidateRequiredFields(); err != nil {
		return err
	}
	config.Challenge.prepareChecker()
	env := &config.Challenge.Env
	if env.DockerCompose != "" {
		return env.loadStagedComposePorts(dir)
	}
	if env.DockerCtx == "" {
		env.DockerCtx = core.DEFAULT_DOCKER_FILE
	}
	return env.ExtractPorts()
}

func validateChallengeFile(challengeDir, relativePath, field string) error {
	resolvedPath, err := utils.ResolvePathWithin(challengeDir, relativePath)
	if err != nil {
		return fmt.Errorf("invalid %s %q: %w", field, relativePath, err)
	}
	if err := utils.ValidateFileExists(resolvedPath); err != nil {
		return fmt.Errorf("invalid %s %q: %w", field, relativePath, err)
	}
	return nil
}

func validateChallengeDir(challengeDir, relativePath, field string) error {
	resolvedPath, err := utils.ResolvePathWithin(challengeDir, relativePath)
	if err != nil {
		return fmt.Errorf("invalid %s %q: %w", field, relativePath, err)
	}
	if err := utils.ValidateDirExists(resolvedPath); err != nil {
		return fmt.Errorf("invalid %s %q: %w", field, relativePath, err)
	}
	return nil
}

func (config *ChallengeEnv) ValidateRequiredFields(_ string, challdir string) error {
	if config.StaticContentDir != "" {
		if err := validateChallengeDir(challdir, config.StaticContentDir, "static_dir"); err != nil {
			return err
		}
	}
	if config.DockerCompose != "" {
		if config.DockerCtx != "" {
			return errors.New("choose docker_context or docker_compose, not both")
		}
		return config.ExtractPortsCompose(challdir)
	}
	if err := config.ExtractPorts(); err != nil {
		return err
	}
	if config.DockerCtx == "" {
		config.DockerCtx = core.DEFAULT_DOCKER_FILE
	}
	if err := validateChallengeFile(challdir, config.DockerCtx, "docker_context"); err != nil {
		return err
	}
	for _, env := range config.EnvironmentVars {
		if !environmentKeyPattern.MatchString(env.Key) {
			return fmt.Errorf("invalid environment variable key %q", env.Key)
		}
		if err := validateChallengeFile(challdir, env.Value, "environment variable value"); err != nil {
			return err
		}
	}

	if config.Traffic != "" && !cr.IsValidTrafficType(config.Traffic) {
		return fmt.Errorf("not a valid traffic type provided, required (%v), got %s", cr.GetValidTrafficTypes(), config.Traffic)
	}

	return nil
}

func (config *ChallengeEnv) ExtractPorts() error {
	if config.DockerCompose == "" {
		if len(config.Ports) == 0 && config.DefaultPort == 0 {
			return errors.New("some port is required to be specified by the challenge")
		}
		if len(config.Ports) > int(core.MAX_PORT_PER_CHALL) {
			return fmt.Errorf("max ports allowed for challenge : %d given : %d", core.MAX_PORT_PER_CHALL, len(config.Ports))
		}
		seen := make(map[uint32]bool, len(config.Ports))
		for _, port := range config.Ports {
			if port == 0 || port > 65535 {
				return fmt.Errorf("container port %d is outside 1-65535", port)
			}
			if seen[port] {
				return fmt.Errorf("container port %d is duplicated", port)
			}
			seen[port] = true
		}

		if config.DefaultPort == 0 {
			config.DefaultPort = config.Ports[0]
			log.Warnf("default port is 0 for challenge with default port : %d", config.Ports[0])
		} else if !seen[config.DefaultPort] {
			return fmt.Errorf("default port %d was not found in assigned ports", config.DefaultPort)
		}
	}

	return nil
}

func (config *ChallengeEnv) ExtractPortsCompose(challdir string) error {
	if config.DockerCompose != "" {
		composePath, err := utils.ResolvePathWithin(challdir, config.DockerCompose)
		if err != nil {
			return err
		}
		extractPorts := utils.ExtractPortsFromCompose
		if config.checker != nil {
			extractPorts = func(path string) ([]string, error) {
				return utils.ExtractPortsFromCheckerCompose(path, config.checker.Sudo)
			}
		}
		portVariables, err := extractPorts(composePath)
		if err != nil {
			return fmt.Errorf("extract compose ports: %w", err)
		}
		return config.setComposePorts(portVariables)
	}
	return nil
}

func (config *ChallengeEnv) loadStagedComposePorts(dir string) error {
	data, err := os.ReadFile(filepath.Join(dir, "compose-ports.json"))
	if os.IsNotExist(err) {
		// Older stages have no derived metadata. Recover only from staged
		// inputs, never from the original (possibly changed) source tree.
		if err := config.restoreLegacyComposePorts(dir); err != nil {
			return fmt.Errorf("cannot restore legacy Compose stage: %w; restage the challenge from its source to regenerate compose-ports.json", err)
		}
		return nil
	}
	if err != nil {
		return err
	}
	var portVariables []string
	if err := json.Unmarshal(data, &portVariables); err != nil {
		return err
	}
	return config.setComposePorts(portVariables)
}

func (config *ChallengeEnv) restoreLegacyComposePorts(dir string) error {
	name := filepath.Base(filepath.Clean(dir))
	if !IsValidChallengeName(name) {
		return errors.New("invalid staged challenge directory name")
	}
	archive := filepath.Join(dir, name+".tar.gz")
	if _, err := os.Lstat(archive); os.IsNotExist(err) {
		return config.ExtractPortsCompose(dir)
	} else if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "beast-legacy-compose-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	archive, err = utils.ResolvePathWithin(dir, name+".tar.gz")
	if err != nil {
		return err
	}
	context := filepath.Join(tmp, "context")
	if err := utils.ExtractTarGzip(archive, context); err != nil {
		return err
	}
	return config.ExtractPortsCompose(context)
}

func (config *ChallengeEnv) setComposePorts(portVariables []string) error {
	if len(portVariables) == 0 {
		return errors.New("some port is required to be specified by the challenge")
	}
	if len(portVariables) > int(core.MAX_PORT_PER_CHALL) {
		return fmt.Errorf("max ports allowed for challenge: %d given: %d", core.MAX_PORT_PER_CHALL, len(portVariables))
	}
	for i, name := range portVariables {
		if !environmentKeyPattern.MatchString(name) || utils.StringInSlice(name, portVariables[:i]) {
			return fmt.Errorf("invalid or duplicate Compose port variable %q", name)
		}
	}

	config.PortVariables = portVariables
	if config.DefaultPortVar == "" {
		config.DefaultPortVar = config.PortVariables[0]
		log.Warnf("default port variable is empty, settting it to %s", config.PortVariables[0])
	}
	if !utils.StringInSlice(config.DefaultPortVar, config.PortVariables) {
		return fmt.Errorf("default port variable: %s was not found", config.DefaultPortVar)
	}
	return nil
}

// Metadata related to author of the challenge, this structure includes
//
//   - Name - Name of the author of the challenge
//   - Email - Email of the author
//
// ```toml
// # Optional fields
// name = ""
//
// # Required Fields
// email = ""
// ```
type Author struct {
	Name  string `toml:"name"`
	Email string `toml:"email"`
}

func (config *Author) ValidateRequiredFields() error {
	if config.Email == "" {
		return errors.New("challenge author email is required")
	}
	address, err := mail.ParseAddress(config.Email)
	if err != nil || address.Address != config.Email {
		return fmt.Errorf("invalid challenge author email %q", config.Email)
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

func (config *Resources) ValidateRequiredFields() error {
	if Cfg == nil {
		return errors.New("global configuration is not initialized")
	}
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
	if err := cr.ValidateResourceLimits(config.CPUShares, config.CPUsLimit, config.Memory, config.PidsLimit); err != nil {
		return fmt.Errorf("invalid challenge resource limits: %w", err)
	}
	if config.CPUShares > Cfg.CPUShares {
		return fmt.Errorf("cpu_shares %d exceeds global limit %d", config.CPUShares, Cfg.CPUShares)
	}
	if config.Memory > Cfg.Memory {
		return fmt.Errorf("memory_limit %d exceeds global limit %d", config.Memory, Cfg.Memory)
	}
	if config.PidsLimit > Cfg.PidsLimit {
		return fmt.Errorf("pids_limit %d exceeds global limit %d", config.PidsLimit, Cfg.PidsLimit)
	}
	if config.CPUsLimit > Cfg.CPUsLimit {
		return fmt.Errorf("cpuslimit %.2f exceeds global limit %.2f", config.CPUsLimit, Cfg.CPUsLimit)
	}
	return nil
}
