package manager

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sdslabs/beastv4/core/cache"
	"github.com/sdslabs/beastv4/pkg/auth"
	"github.com/sdslabs/beastv4/pkg/remoteManager"

	"github.com/sdslabs/beastv4/core"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	coreUtils "github.com/sdslabs/beastv4/core/utils"
	"github.com/sdslabs/beastv4/utils"

	log "github.com/sirupsen/logrus"
)

const (
	maxChallengeArchiveFiles = 4096
	maxChallengeArchiveBytes = 512 << 20
)

type ChallengePreview struct {
	Name            string
	Category        string
	Tags            []string
	Ports           []database.Port
	Assets          []string
	AdditionalLinks []string
	Desc            string
	Points          uint
}

func activeLocalServerName() (string, bool) {
	if server, exists := cfg.Cfg.AvailableServers[core.LOCALHOST]; exists && server.Active && cfg.Cfg.UseLocalDockerDaemon(core.LOCALHOST) {
		return core.LOCALHOST, true
	}
	names := make([]string, 0, len(cfg.Cfg.AvailableServers))
	for name := range cfg.Cfg.AvailableServers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if server := cfg.Cfg.AvailableServers[name]; server.Active && cfg.Cfg.UseLocalDockerDaemon(name) {
			return name, true
		}
	}
	return "", false
}

// This if the function which validates the challenge directory
// which is provided as an arguments. This validtions includes
// * A valid directory pointed by challengeDir
// * Valid config file for the challenge in the challengeDir root named as beast.toml
// * Valid challenge directory name in accordance to the challenge config.
func ValidateChallengeConfig(challengeDir string) error {
	configFile := filepath.Join(challengeDir, core.CHALLENGE_CONFIG_FILE_NAME)

	log.Debug("Checking beast.toml file existence validity")
	err := utils.ValidateFileExists(configFile)
	if err != nil {
		return err
	}

	config, err := cfg.LoadChallengeConfig(configFile)
	if err != nil {
		return err
	}

	challengeName := filepath.Base(challengeDir)
	if challengeName != config.Challenge.Metadata.Name {
		return fmt.Errorf("name of the challenge directory(%s) should match the name provided in the config file(%s)", challengeName, config.Challenge.Metadata.Name)
	}

	// log.Debugf("Parsed config file is : %s", config)
	err = config.ValidateRequiredFields(challengeDir)
	if err != nil {
		return err
	}

	log.Debug("Challenge config file beast.toml is valid")
	return nil
}

// Validates a directory which is considered as a challenge directory
// The function returns an error if the directory is not valid or if it
// does not have valid structure required by beast.
func ValidateChallengeDir(challengeDir string) error {
	log.Debugf("Validating Directory : %s", challengeDir)

	err := utils.ValidateDirExists(challengeDir)
	if err != nil {
		return err
	}

	err = ValidateChallengeConfig(challengeDir)
	if err != nil {
		return err
	}

	log.Infof("Challenge directory validated")
	return nil
}

func getContextDirPath(dirPath string) (string, error) {
	absContextDir, err := filepath.Abs(dirPath)
	if err != nil {
		return "", fmt.Errorf("unable to get absolute context directory of given context directory %q: %v", dirPath, err)
	}

	err = utils.ValidateDirExists(absContextDir)
	if err != nil {
		return "", err
	}

	return absContextDir, nil
}

func UpdateOrCreateChallengeDbEntry(challEntry *database.Challenge, config cfg.BeastChallengeConfig, defaultauthorpassword string) error {
	// Challenge is nil, which means the challenge entry does not exist
	// So create a new challenge entry on the basis of the fields provided
	// in the config file for the challenge.
	if challEntry.Name == "" {
		// For creating a new entry for the challenge first create an entry
		// in the challenge table using the config file.
		userEntry, err := database.QueryFirstUserEntry("email", config.Author.Email)
		if err != nil {
			return fmt.Errorf("error while querying user with email %s", config.Author.Email)
		}

		tags := make([]*database.Tag, len(config.Challenge.Metadata.Tags))

		for i, tag := range config.Challenge.Metadata.Tags {
			tags[i] = &database.Tag{
				TagName: tag,
			}
			if err = database.QueryOrCreateTagEntry(tags[i]); err != nil {
				return fmt.Errorf("error while querying the tags for challenge(%s) : %v", config.Challenge.Metadata.Name, err)
			}
		}

		users := make([]*database.User, len(config.Maintainers)+1)

		for i, user := range config.Maintainers {
			u, err := database.QueryFirstUserEntry("email", user.Email)
			if err != nil {
				return fmt.Errorf("error while querying user with email %s", user.Email)
			}
			if u.ID == 0 || u.Status != 0 || (u.Role != core.USER_ROLES["author"] && u.Role != core.USER_ROLES["maintainer"] && u.Role != core.USER_ROLES["admin"]) {
				return fmt.Errorf("maintainer %s is not an active manager account", user.Email)
			}
			users[i] = &u
		}

		if userEntry.Email == "" {
			if defaultauthorpassword == "" {
				return fmt.Errorf("author %s does not exist and no creation password was provided", config.Author.Email)
			}
			log.Infof("User with the given email does not exist : %v, creating this user", config.Author.Email)
			authModel, err := auth.CreateModel(config.Author.Email, defaultauthorpassword, core.USER_ROLES["author"])
			if err != nil {
				return fmt.Errorf("create author credentials: %w", err)
			}
			newUser := database.User{
				Name:      config.Author.Name,
				AuthModel: authModel,
				Email:     config.Author.Email,
			}
			err = database.CreateUserEntry(&newUser)
			if err != nil {
				return err
			}
			userEntry = newUser
			log.Infof("Author with the email address %v is created", config.Author.Email)
		} else {
			if userEntry.Status != 0 || (userEntry.Role != core.USER_ROLES["author"] && userEntry.Role != core.USER_ROLES["admin"]) {
				return fmt.Errorf("author %s is not an active author account", userEntry.Email)
			}
			if config.Author.Name != "" && userEntry.Name != config.Author.Name {
				return fmt.Errorf("author name for %s does not match the existing account", userEntry.Email)
			}
		}

		users[len(config.Maintainers)] = &userEntry

		assetsURL := make([]string, len(config.Challenge.Metadata.Assets))
		copy(assetsURL, config.Challenge.Metadata.Assets)
		if config.Challenge.Metadata.MaxPoints > 0 {
			log.Debugf("Setting points for challenge %s equal to it's maxpoints = %d", config.Challenge.Metadata.Name, config.Challenge.Metadata.MaxPoints)
			config.Challenge.Metadata.Points = config.Challenge.Metadata.MaxPoints
		} else {
			log.Debugf("MinPoints for challenge %s is not set. Setting it equal to its points = %d", config.Challenge.Metadata.Name, config.Challenge.Metadata.Points)
			config.Challenge.Metadata.MaxPoints = config.Challenge.Metadata.Points
		}
		if config.Challenge.Metadata.MinPoints == 0 {
			log.Debugf("MinPoints for challenge %s is not set. Setting it equal to its points = %d", config.Challenge.Metadata.Name, config.Challenge.Metadata.Points)
			config.Challenge.Metadata.MinPoints = config.Challenge.Metadata.Points
		}
		availableServerHostname := core.LOCALHOST
		if config.Challenge.Metadata.Type != core.STATIC_CHALLENGE_TYPE_NAME {
			availableServer, serverErr := remoteManager.ServerQueue.GetNextAvailableInstance()
			if serverErr == nil {
				availableServerHostname = availableServer.Name
			} else {
				localServerName, exists := activeLocalServerName()
				if !exists {
					return fmt.Errorf("no active challenge server is available")
				}
				availableServerHostname = localServerName
			}
		}
		if config.Challenge.Metadata.Difficulty == "" {
			log.Debug("Setting difficulty to default(medium)")
			config.Challenge.Metadata.Difficulty = "medium"
		}

		deploymentType := core.DEPLOYMENT_TYPES["standard_docker"]
		if config.Challenge.Env.DockerCompose != "" {
			deploymentType = core.DEPLOYMENT_TYPES["docker_compose"]
		}

		*challEntry = database.Challenge{
			Name:               config.Challenge.Metadata.Name,
			AuthorID:           userEntry.ID,
			Format:             config.Challenge.Metadata.Type,
			Status:             core.DEPLOY_STATUS["undeployed"],
			MaxAttemptLimit:    config.Challenge.Metadata.MaxAttemptLimit,
			PreReqs:            strings.Join(config.Challenge.Metadata.PreReqs, core.DELIMITER),
			DynamicFlag:        config.Challenge.Metadata.DynamicFlag,
			Flag:               config.Challenge.Metadata.Flag,
			Type:               config.Challenge.Metadata.Type,
			Description:        config.Challenge.Metadata.Description,
			Assets:             strings.Join(assetsURL, core.DELIMITER),
			AdditionalLinks:    strings.Join(config.Challenge.Metadata.AdditionalLinks, core.DELIMITER),
			Points:             config.Challenge.Metadata.Points,
			MinPoints:          config.Challenge.Metadata.MinPoints,
			MaxPoints:          config.Challenge.Metadata.MaxPoints,
			Difficulty:         config.Challenge.Metadata.Difficulty,
			ServerDeployed:     availableServerHostname,
			DeploymentType:     deploymentType,
			Instanced:          config.Challenge.Metadata.Instanced,
			InstanceExpiration: config.Challenge.Metadata.InstanceExpiration,
		}

		if challEntry.Instanced {
			challEntry.InstanceExpiration = config.Challenge.Metadata.GetInstanceExpiration()
		}
		err = database.CreateChallengeEntry(challEntry)
		if err != nil {
			return fmt.Errorf("error while creating chall entry with config : %s : %v", err, challEntry)
		}

		for _, hint := range config.Challenge.Metadata.Hints {
			hintEntry := database.Hint{
				ChallengeID: challEntry.ID,
				Points:      hint.Points,
				Description: hint.Text,
			}

			err := database.CreateHintEntry(&hintEntry)
			if err != nil {
				return fmt.Errorf("error while creating hint entry: %v", err)
			}
		}

		if err := database.SetChallengeRelations(challEntry, tags, users); err != nil {
			return fmt.Errorf("set challenge relations: %w", err)
		}
	}

	allocatedPorts, err := database.GetAllocatedPorts(*challEntry)
	if err != nil {
		return fmt.Errorf("error while getting allocated ports for : %s : %s", challEntry.Name, err)
	}

	isAllocated := func(port uint32) bool {
		for i, p := range allocatedPorts {
			if port == p.PortNo {
				allocatedPorts[len(allocatedPorts)-1], allocatedPorts[i] = allocatedPorts[i], allocatedPorts[len(allocatedPorts)-1]
				allocatedPorts = allocatedPorts[:len(allocatedPorts)-1]
				return true
			}
		}

		return false
	}

	if challEntry.ContainerId != "" {
		portOwner := challEntry.ContainerId
		if challEntry.DeploymentType == core.DEPLOYMENT_TYPES["docker_compose"] {
			portOwner = utils.ProjectNameNotInstanced(challEntry.Name)
		}

		hostPorts, err := cache.GetContainerPortsOnHost(challEntry.ServerDeployed, portOwner)
		if err != nil {
			return fmt.Errorf("error while parsing host port for challenge %s : %s", challEntry.Name, err)
		}
		// Once the challenge entry has been created, add entries to the ports
		// table in the database with the ports to expose
		// for the challenge.
		// TODO: Do all this under a database transaction so that if any port
		// request is not available
		for _, port := range hostPorts {
			if isAllocated(port) {
				// The port has already been allocated to the challenge
				// Do nothing for this.
				continue
			}

			portEntry := database.Port{
				ChallengeID: challEntry.ID,
				Server:      challEntry.ServerDeployed,
				PortNo:      port,
			}

			gotPort, err := database.PortEntryGetOrCreate(&portEntry)
			if err != nil {
				return err
			}

			// var gotChall database.Challenge
			// database.Db.Model(&gotPort).Related(&gotChall)

			if gotPort.ChallengeID != challEntry.ID {
				return fmt.Errorf("the port %d requested is already in use by another challenge", gotPort.PortNo)
			}
		}
	}

	if len(allocatedPorts) > 0 {
		if err = database.DeleteRelatedPorts(allocatedPorts); err != nil {
			return fmt.Errorf("there was an error while deleting the ports which were already allocated to the challenge : %s : %s", challEntry.Name, err)
		}
	}

	return nil
}

// Provides the Static Content Folder Name from the config
func GetStaticContentDir(configFile, contextDir string) (string, error) {
	config, err := cfg.LoadChallengeConfig(configFile)
	if err != nil {
		return "", fmt.Errorf("error while decoding file : %s", configFile)
	}
	relativeStaticContentDir := config.Challenge.Env.StaticContentDir
	if relativeStaticContentDir == "" {
		relativeStaticContentDir = core.PUBLIC
	}
	return filepath.Join(contextDir, relativeStaticContentDir), nil
}

// Takes and save the data to transaction table
func LogTransaction(identifier string, action string, authorization string) error {
	log.Debugf("Logging transaction for %s on %s", action, identifier)

	challenge, err := database.QueryFirstChallengeEntry("name", identifier)
	if err != nil {
		return fmt.Errorf("error while querying challenge: %s", identifier)
	}

	userName, err := coreUtils.GetUser(authorization)
	if err != nil {
		return fmt.Errorf("resolve transaction user: %w", err)
	}

	user, err := database.QueryFirstUserEntry("username", userName)
	if err != nil {
		return fmt.Errorf("error while querying user corresponding to request: %s", err)
	}

	TransactionEntry := database.Transaction{
		Action:      action,
		UserID:      user.ID,
		ChallengeID: challenge.ID,
	}

	log.Infof("Trying %s for challenge with identifier : %s", action, identifier)
	err = database.SaveTransaction(&TransactionEntry)
	return err
}

// Copies the Static content to the staging/static/folder
func CopyToStaticContent(challengeName, staticContentDir string) error {
	dirPath := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, challengeName, core.BEAST_STATIC_FOLDER)
	if _, err := os.Lstat(dirPath); err == nil {
		if err := utils.RemoveDirRecursively(dirPath); err != nil {
			return fmt.Errorf("clear static content: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect static content destination: %w", err)
	}

	err := utils.ValidateDirExists(staticContentDir)
	if err != nil {
		log.Warnf("%s : There is no static directory inside challenge, skipping copy.", challengeName)
		return nil
	}

	if err := utils.CopyDirectory(staticContentDir, dirPath); err != nil {
		return err
	}
	return filepath.WalkDir(dirPath, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("static asset is a symbolic link: %s", path)
		}
		mode := os.FileMode(0644)
		if entry.IsDir() {
			mode = 0755
		}
		return os.Chmod(path, mode)
	})
}

func GetAvailableChallenges() ([]string, error) {
	var challsNameList []string

	for _, gitRemote := range cfg.Cfg.GitRemotes {
		if gitRemote.Active {
			challengesDirRoot := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_REMOTES_DIR, gitRemote.RemoteName, core.BEAST_REMOTE_CHALLENGE_DIR)

			err, challenges := utils.GetDirsInDir(challengesDirRoot)
			if err != nil {
				log.Errorf("Error while getting available challenges : %s", err)
				return nil, err
			}
			challsNameList = append(challsNameList, challenges...)
		}
	}
	return challsNameList, nil
}

// ExtractChallengeNamesFromFileNames extracts names of challenges from an array of filenames (git style file paths)
func ExtractChallengeNamesFromFileNames(fileNames []string) []string {
	var challengeNames []string
	set := utils.EmptySet() // A set to help avoid duplicate entries
	for _, fileName := range fileNames {
		filePathArr := strings.Split(fileName, "/")
		if len(filePathArr) > 2 && filePathArr[0] == core.BEAST_REMOTE_CHALLENGE_DIR {
			challengeName := filePathArr[1]
			if !set.Contains(challengeName) {
				challengeNames = append(challengeNames, challengeName)
				set.Add(challengeName)
			}
		}
	}

	return challengeNames
}

// Unzips challenge folder in a destination directory
func UnzipChallengeFolder(zipContextPath, dstPath string) (string, error) {
	baseFileName := filepath.Base(zipContextPath)
	targetDir := filepath.Join(dstPath, strings.TrimSuffix(baseFileName, filepath.Ext(baseFileName)))

	reader, err := zip.OpenReader(zipContextPath)
	if err != nil {
		return "", err
	}
	defer reader.Close()

	destination, err := filepath.Abs(targetDir)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(destination); err == nil {
		return "", fmt.Errorf("archive destination already exists: %s", destination)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(destination, 0700); err != nil {
		return "", err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(destination)
		}
	}()

	if len(reader.File) > maxChallengeArchiveFiles {
		return "", fmt.Errorf("archive contains too many entries: %d (maximum %d)", len(reader.File), maxChallengeArchiveFiles)
	}

	var totalSize uint64
	seen := make(map[string]struct{}, len(reader.File))
	for _, f := range reader.File {
		if f.UncompressedSize64 > maxChallengeArchiveBytes-totalSize {
			return "", fmt.Errorf("archive expands beyond the %d-byte limit", maxChallengeArchiveBytes)
		}
		totalSize += f.UncompressedSize64

		relPath, err := safeArchivePath(f.Name)
		if err != nil {
			return "", err
		}
		if _, exists := seen[relPath]; exists {
			return "", fmt.Errorf("archive contains duplicate path %q", f.Name)
		}
		seen[relPath] = struct{}{}

		if err := unzipFile(f, destination, relPath); err != nil {
			return "", err
		}
	}
	complete = true
	return targetDir, nil
}

func safeArchivePath(name string) (string, error) {
	if name == "" || strings.ContainsRune(name, '\x00') || strings.Contains(name, `\`) {
		return "", fmt.Errorf("archive contains invalid path %q", name)
	}
	relPath := filepath.Clean(filepath.FromSlash(name))
	if relPath == "." || filepath.IsAbs(relPath) || relPath == ".." || strings.HasPrefix(relPath, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("archive path escapes destination: %q", name)
	}
	return relPath, nil
}

func unzipFile(f *zip.File, destination, relPath string) error {
	filePath := filepath.Join(destination, relPath)

	if f.FileInfo().IsDir() {
		return os.MkdirAll(filePath, 0755)
	}
	if !f.Mode().IsRegular() {
		return fmt.Errorf("archive contains unsupported entry %q with mode %s", f.Name, f.Mode())
	}

	if err := os.MkdirAll(filepath.Dir(filePath), 0755); err != nil {
		return err
	}

	mode := f.Mode().Perm() & 0777
	destinationFile, err := os.OpenFile(filePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}

	zippedFile, err := f.Open()
	if err != nil {
		_ = destinationFile.Close()
		return err
	}

	written, copyErr := io.Copy(destinationFile, io.LimitReader(zippedFile, int64(f.UncompressedSize64)+1))
	closeSourceErr := zippedFile.Close()
	closeDestinationErr := destinationFile.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeSourceErr != nil {
		return closeSourceErr
	}
	if closeDestinationErr != nil {
		return closeDestinationErr
	}
	if written != int64(f.UncompressedSize64) {
		_ = os.Remove(filePath)
		return fmt.Errorf("archive entry %q size does not match its header", f.Name)
	}
	if err := os.Chmod(filePath, mode); err != nil {
		return err
	}
	return nil
}

// CopyFile copies one regular file without following links or replacing a path.
func CopyFile(src, dst string) error {
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !srcInfo.Mode().IsRegular() {
		return fmt.Errorf("source is not a regular file: %s", src)
	}

	srcFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	dstFile, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, srcInfo.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(dstFile, srcFile); err != nil {
		_ = dstFile.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := dstFile.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return nil
}

// CopyDir copies a directory tree without following links or replacing paths.
func CopyDir(src, dst string) error {
	srcInfo, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !srcInfo.IsDir() || srcInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("source is not a directory: %s", src)
	}

	if err := os.Mkdir(dst, srcInfo.Mode().Perm()); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			if err := CopyDir(srcPath, dstPath); err != nil {
				return err
			}
			continue
		}
		if err := CopyFile(srcPath, dstPath); err != nil {
			return err
		}
	}
	return nil
}

func UpdateChallenges(defaultauthorpassword string) {
	beastRemoteDir := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_REMOTES_DIR)

	for _, gitRemote := range cfg.Cfg.GitRemotes {
		if !gitRemote.Active {
			continue
		}

		challengeDir := filepath.Join(beastRemoteDir, gitRemote.RemoteName, core.BEAST_REMOTE_CHALLENGE_DIR)
		depthChall := strings.Count(challengeDir, string(os.PathSeparator)) + 1
		dirs := utils.GetAllDirectoriesNameTillDepth(challengeDir, depthChall)

		uploadsDir := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_UPLOADS_DIR)
		depthUploads := strings.Count(uploadsDir, string(os.PathSeparator)) + 1
		uploadedChalls := utils.GetAllDirectoriesNameTillDepth(uploadsDir, depthUploads)

		dirs = append(dirs, uploadedChalls...)

		for _, dir := range dirs {

			configFile := filepath.Join(dir, core.CHALLENGE_CONFIG_FILE_NAME)
			config, err := cfg.LoadChallengeConfig(configFile)
			if err != nil {
				log.Errorf("Error while decoding challenge config file for challenge dir %s: %s", dir, err.Error())
				continue
			}
			challengeName := utils.GetCurrentDirectoryName(dir)

			err = config.ValidateRequiredFields(dir)
			if err != nil {
				log.Errorf("Error while validating required fields in the challenge directory %s : %s", dir, err)
				continue
			}

			// Validate challenge directory name with the name of the challenge
			// provided in the config file for the beast. There should be no
			// conflict in the name.
			if challengeName != config.Challenge.Metadata.Name {
				log.Errorf("Name of the challenge directory(%s) should match the name provided in the config file(%s)",
					challengeName,
					config.Challenge.Metadata.Name)
				continue
			}

			challenge, _, err := database.FindFirstChallengeEntry("name", config.Challenge.Metadata.Name)
			if err != nil {
				log.Errorf("Error while querying challenge %s : %s", config.Challenge.Metadata.Name, err)
				continue
			}

			// Using the challenge dir we got, update the database entries for the challenge.
			err = UpdateOrCreateChallengeDbEntry(&challenge, config, defaultauthorpassword)
			if err != nil {
				log.Errorf("An error occured while creating db entry for challenge :: %s", challengeName)
				log.Errorf("Db error : %s", err)
				continue
			}

		}
	}
	log.Debugf("Challenges updated in Db")
}

func ValidateFlag(flag, challenge_name string) error {
	if challenge_name == "" {
		log.Errorf("Challenge name is empty")
		return fmt.Errorf("challenge name is empty")
	}

	if flag == "" {
		log.Errorf("Flag for challenge %s is empty", challenge_name)
		return fmt.Errorf("flag for challenge %s is empty", challenge_name)
	}

	dynamicflag := database.DynamicFlag{
		Name: challenge_name,
		Flag: flag,
	}
	err := database.CreateDynamicFlagEntry(&dynamicflag)

	if err != nil {
		log.Errorf("Error while creating dynamic flag for challenge %s : %s", challenge_name, err)
		return err
	}
	return nil
}
