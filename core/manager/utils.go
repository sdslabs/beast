package manager

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sdslabs/beastv4/pkg/auth"
	"github.com/sdslabs/beastv4/pkg/remoteManager"

	"github.com/sdslabs/beastv4/core"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	coreUtils "github.com/sdslabs/beastv4/core/utils"
	"github.com/sdslabs/beastv4/utils"

	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
	database.DBMux.Lock()
	defer database.DBMux.Unlock()
	var updated database.Challenge
	err := database.Db.Transaction(func(tx *gorm.DB) error {
		// Reload under the same row lock used by submission/configuration updates.
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("name = ?", config.Challenge.Metadata.Name).First(&updated).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		creating := errors.Is(err, gorm.ErrRecordNotFound)
		if !creating && updated.Instanced != config.Challenge.Metadata.Instanced {
			return fmt.Errorf("cannot change challenge instancing mode")
		}
		// Resolve and validate ownership for both creation and redeployment.
		var userEntry database.User
		err = tx.Where("email = ?", config.Author.Email).First(&userEntry).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return fmt.Errorf("query author %s: %w", config.Author.Email, err)
		}

		tags := make([]*database.Tag, len(config.Challenge.Metadata.Tags))

		for i, tag := range config.Challenge.Metadata.Tags {
			tags[i] = &database.Tag{
				TagName: tag,
			}
			if err = tx.FirstOrCreate(tags[i], database.Tag{TagName: tag}).Error; err != nil {
				return fmt.Errorf("error while querying the tags for challenge(%s) : %v", config.Challenge.Metadata.Name, err)
			}
		}

		users := make([]*database.User, len(config.Maintainers)+1)

		for i, user := range config.Maintainers {
			var u database.User
			if err := tx.Where("email = ?", user.Email).First(&u).Error; err != nil {
				return fmt.Errorf("query maintainer %s: %w", user.Email, err)
			}
			if u.ID == 0 || !auth.UserStatusAllowsAccess(u.Status) || (u.Role != core.USER_ROLES["author"] && u.Role != core.USER_ROLES["maintainer"] && u.Role != core.USER_ROLES["admin"]) {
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
			err = tx.Create(&newUser).Error
			if err != nil {
				return err
			}
			userEntry = newUser
			log.Infof("Author with the email address %v is created", config.Author.Email)
		} else {
			if !auth.UserStatusAllowsAccess(userEntry.Status) || (userEntry.Role != core.USER_ROLES["author"] && userEntry.Role != core.USER_ROLES["admin"]) {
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
		if !creating {
			availableServerHostname = updated.ServerDeployed
		} else if config.Challenge.Metadata.Type != core.STATIC_CHALLENGE_TYPE_NAME {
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

		desired := database.Challenge{
			Name:            config.Challenge.Metadata.Name,
			AuthorID:        userEntry.ID,
			Format:          config.Challenge.Metadata.Type,
			Status:          core.DEPLOY_STATUS["undeployed"],
			MaxAttemptLimit: config.Challenge.Metadata.MaxAttemptLimit,
			PreReqs:         strings.Join(config.Challenge.Metadata.PreReqs, core.DELIMITER),
			DynamicFlag:     config.Challenge.Metadata.DynamicFlag,
			Flag:            config.Challenge.Metadata.Flag,
			Type:            config.Challenge.Metadata.Type,
			Description:     config.Challenge.Metadata.Description,
			Assets:          strings.Join(assetsURL, core.DELIMITER),
			AdditionalLinks: strings.Join(config.Challenge.Metadata.AdditionalLinks, core.DELIMITER),
			Points:          config.Challenge.Metadata.Points,
			MinPoints:       config.Challenge.Metadata.MinPoints,
			MaxPoints:       config.Challenge.Metadata.MaxPoints,
			Difficulty:      config.Challenge.Metadata.Difficulty,
			ServerDeployed:  availableServerHostname,
			DeploymentType:  deploymentType,
			Instanced:       config.Challenge.Metadata.Instanced,
			HasChecker:      config.Challenge.Checker != nil,
			// Keep explicit-vs-default intent; zero resolves against the current
			// global default, just as the staged configuration does at spawn.
			InstanceExpiration: config.Challenge.Metadata.InstanceExpiration,
		}

		if creating {
			if err := tx.Create(&desired).Error; err != nil {
				return err
			}
			updated = desired
		} else {
			// Redeploy is not a rescore: retain current points AND scoring bounds,
			// runtime identity, deployment status, and all player history.
			updates := map[string]interface{}{
				"author_id": desired.AuthorID, "format": desired.Format, "type": desired.Type,
				"max_attempt_limit": desired.MaxAttemptLimit, "pre_reqs": desired.PreReqs,
				"dynamic_flag": desired.DynamicFlag, "flag": desired.Flag,
				"description": desired.Description, "assets": desired.Assets,
				"additional_links": desired.AdditionalLinks, "difficulty": desired.Difficulty,
				"deployment_type": desired.DeploymentType, "instance_expiration": desired.InstanceExpiration,
				"has_checker": desired.HasChecker,
			}
			if err := tx.Model(&updated).Omit(clause.Associations).Updates(updates).Error; err != nil {
				return err
			}
		}

		// Match hints by immutable text/price, not position. Never invalidate a
		// purchase or change its historical charge. Removing/editing a purchased
		// hint requires an explicit administrative migration, not redeployment.
		var hints []database.Hint
		if err := tx.Where("challenge_id = ?", updated.ID).Order("hint_id").Find(&hints).Error; err != nil {
			return err
		}
		used := make(map[uint]bool)
		for _, hint := range config.Challenge.Metadata.Hints {
			matched := false
			for _, old := range hints {
				if !used[old.HintID] && old.Description == hint.Text && old.Points == hint.Points {
					used[old.HintID], matched = true, true
					break
				}
			}
			if !matched {
				entry := database.Hint{ChallengeID: updated.ID, Points: hint.Points, Description: hint.Text}
				if err := tx.Create(&entry).Error; err != nil {
					return err
				}
			}
		}
		for _, hint := range hints {
			if used[hint.HintID] {
				continue
			}
			var purchases int64
			if err := tx.Model(&database.UserHint{}).Where("hint_id = ?", hint.HintID).Count(&purchases).Error; err != nil {
				return err
			}
			if purchases > 0 {
				return fmt.Errorf("cannot remove or edit purchased hint %d", hint.HintID)
			}
			if err := tx.Delete(&hint).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&updated).Association("Tags").Replace(tags); err != nil {
			return err
		}
		if err := tx.Model(&updated).Association("Users").Replace(users); err != nil {
			return err
		}
		return tx.Preload("Tags").Preload("Ports").Preload("Users").First(&updated, updated.ID).Error
	})
	if err == nil {
		*challEntry = updated
	}
	return err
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
