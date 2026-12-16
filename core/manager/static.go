package manager

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sdslabs/beastv4/core"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	coreutils "github.com/sdslabs/beastv4/core/utils"
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/utils"

	log "github.com/sirupsen/logrus"
)

// Deploy the static content container for beast
// The image for the static container should be prebuilt, which can be found
// in /extras/static-content/ of the root of the project
// The image name for the static content docker image shoule be specified in the
// BEAST_STATIC_CONTAINER_NAME:latest variable
// This function does not build the image for static containers.
// A stable, public-only root is mounted read-only at /beast. Challenge directories
// beneath it may be added or replaced without recreating the server container.
// The private staging root (configs and build archives) is never mounted.
func DeployStaticContentContainer() error {
	err := coreutils.CleanupLocalContainer(core.BEAST_STATIC_CONTAINER_NAME)
	if err != nil {
		log.Errorf("Error while cleaning old static content container : %s", err)
		return errors.New("CLEANUP_ERROR")
	}

	images, err := cr.SearchImageByFilter(map[string]string{"reference": fmt.Sprintf("%s:latest", core.BEAST_STATIC_CONTAINER_NAME)})
	if err != nil {
		log.Errorf("Error searching for static content image: %s", err)
		return errors.New("IMAGE_SEARCH_ERROR")
	}
	if len(images) == 0 {
		log.Debugf("Static content image does not exist, build image manually")
		return errors.New("IMAGE_NOT_FOUND_ERROR")
	}

	imageId := strings.TrimPrefix(images[0].ID, "sha256:")

	staticMount, err := staticContentMounts()
	if err != nil {
		return err
	}
	challenges, err := database.QueryAllChallenges()
	if err != nil {
		return fmt.Errorf("query static challenge assets: %w", err)
	}
	if err := reconcilePublicAssets(challenges); err != nil {
		return err
	}
	portMap := cr.PortMapping{
		ContainerPort: core.BEAST_STATIC_CONTAINER_PORT,
		HostPort:      core.BEAST_CHALLENGES_STATIC_PORT,
	}

	containerConfig := cr.CreateContainerConfig{
		PortMapping:   []cr.PortMapping{portMap},
		MountsMap:     staticMount,
		ImageId:       imageId,
		ContainerName: core.BEAST_STATIC_CONTAINER_NAME,
		CPUShares:     cfg.Cfg.CPUShares,
		CPUsLimit:     cfg.Cfg.CPUsLimit,
		Memory:        cfg.Cfg.Memory,
		PidsLimit:     cfg.Cfg.PidsLimit,
	}
	containerId, err := cr.CreateContainerFromImage(&containerConfig)
	if err != nil {
		if containerId != "" {
			log.Errorf("Error while starting the container : %s", err)
			return errors.New("CONTAINER_ERROR")
		}

		log.Errorf("Error while trying to create a container for the challenge: %s", err)
		return errors.New("CONTAINER_ERROR")
	}

	log.Infof("STATIC CONTAINER deployed and started : %s", containerId)

	return nil
}

// This cleans up the container deployed by DeployStaticContentContainer function
// The image is preserved after calling the function and thus need not be build again.
func UndeployStaticContentContainer() error {
	err := coreutils.CleanupLocalContainer(core.BEAST_STATIC_CONTAINER_NAME)
	if err != nil {
		log.Errorf("Error while cleaning old static content container : %s", err)
		return err
	}
	log.Infof("Static content container undeployed")
	return nil
}

// reconcilePublicAssets uses a successful DB snapshot and selected staged assets
// as authority. Validate all available stages before changing publications; an
// unreadable or invalid stage must not trigger a destructive sweep.
func reconcilePublicAssets(challenges []database.Challenge) error {
	selected := make(map[string]cfg.Challenge, len(challenges))
	for _, challenge := range challenges {
		if !cfg.IsValidChallengeName(challenge.Name) {
			return fmt.Errorf("invalid public challenge name %q", challenge.Name)
		}
		stage := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, challenge.Name)
		missing := false
		for _, path := range []string{stage, filepath.Join(stage, core.BEAST_STATIC_FOLDER)} {
			info, err := os.Lstat(path)
			if os.IsNotExist(err) {
				missing = true
				break
			}
			if err != nil {
				return err
			}
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("invalid static asset directory %s", path)
			}
		}
		if missing {
			continue
		}
		config, err := cfg.LoadChallengeConfig(filepath.Join(stage, core.CHALLENGE_CONFIG_FILE_NAME))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("load static assets for %s: %w", challenge.Name, err)
		}
		assets := config.Challenge
		assets.Env.StaticContentDir = core.BEAST_STATIC_FOLDER
		if err := assets.Metadata.ValidateAssets(stage, assets.Env.StaticContentDir); err != nil {
			return fmt.Errorf("validate static assets for %s: %w", challenge.Name, err)
		}
		selected[challenge.Name] = assets
	}
	mounts, err := staticContentMounts()
	if err != nil {
		return err
	}
	for name, assets := range selected {
		stage := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, name)
		if err := publishAssets(stage, name, assets); err != nil {
			return err
		}
	}
	for root := range mounts {
		entries, err := os.ReadDir(root)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if _, ok := selected[entry.Name()]; !ok {
				if err := os.RemoveAll(filepath.Join(root, entry.Name())); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// staticContentMounts always returns the same public-only bind source. Never
// replace this directory: Docker binds its inode, not its pathname.
func staticContentMounts() (map[string]string, error) {
	root := filepath.Join(core.BEAST_GLOBAL_DIR, "public-assets")
	if err := makePublicDir(root, "."); err != nil {
		return nil, err
	}
	return map[string]string{root: core.BEAST_STAGING_AREA_MOUNT_POINT}, nil
}

// makePublicDir explicitly sets traversal permissions despite a restrictive
// umask, without changing permissions on private ancestors of the public root.
func makePublicDir(root, relative string) error {
	path := root
	parts := strings.Split(filepath.Clean(relative), string(filepath.Separator))
	for i := -1; i < len(parts); i++ {
		if i >= 0 {
			path = filepath.Join(path, parts[i])
		}
		if err := os.Mkdir(path, 0755); err != nil && !os.IsExist(err) {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("invalid public directory %s", path)
		}
		if err := os.Chmod(path, 0755); err != nil {
			return err
		}
	}
	return nil
}

func publishAssets(src, name string, challenge cfg.Challenge) error {
	if !cfg.IsValidChallengeName(name) {
		return fmt.Errorf("invalid public challenge name %q", name)
	}
	if err := challenge.Metadata.ValidateAssets(src, challenge.Env.StaticContentDir); err != nil {
		return err
	}
	mounts, err := staticContentMounts()
	if err != nil {
		return err
	}
	for root := range mounts {
		tmp, err := os.MkdirTemp(root, ".publish-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		if err := os.Chmod(tmp, 0755); err != nil {
			return err
		}
		for _, asset := range challenge.Metadata.Assets {
			dst := filepath.Join(tmp, core.BEAST_STATIC_FOLDER, asset)
			if err := makePublicDir(tmp, filepath.Join(core.BEAST_STATIC_FOLDER, filepath.Dir(asset))); err != nil {
				return err
			}
			source, err := utils.ResolvePathWithin(filepath.Join(src, challenge.Env.StaticContentDir), asset)
			if err != nil {
				return err
			}
			if err := utils.CopyFile(source, dst); err != nil {
				return err
			}
			if err := os.Chmod(dst, 0644); err != nil {
				return err
			}
		}
		if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
			return err
		}
		return os.Rename(tmp, filepath.Join(root, name))
	}
	return nil
}

// stageAssets preserves selected-assets-only staging and publishes a separate
// copy; configs and build context must never enter the server's mount.
func stageAssets(src, stage string, challenge cfg.Challenge) error {
	if err := challenge.Metadata.ValidateAssets(src, challenge.Env.StaticContentDir); err != nil {
		return err
	}
	dst := filepath.Join(stage, core.BEAST_STATIC_FOLDER)
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	root := filepath.Join(src, challenge.Env.StaticContentDir)
	for _, name := range challenge.Metadata.Assets {
		source, err := utils.ResolvePathWithin(root, name)
		if err != nil {
			return err
		}
		if challenge.Checker != nil {
			if err := rejectCheckerAsset(src, source, name); err != nil {
				return err
			}
		}
		target := filepath.Join(dst, name)
		if err := makePublicDir(dst, filepath.Dir(name)); err != nil {
			return err
		}
		if err := utils.CopyFile(source, target); err != nil {
			return err
		}
		if err := os.Chmod(target, 0644); err != nil {
			return err
		}
	}
	challenge.Env.StaticContentDir = core.BEAST_STATIC_FOLDER
	return publishAssets(stage, filepath.Base(stage), challenge)
}
