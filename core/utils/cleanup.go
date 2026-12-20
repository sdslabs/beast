package utils

import (
	"fmt"
	"regexp"

	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/cache"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/pkg/remoteManager"
	"github.com/sdslabs/beastv4/utils"

	log "github.com/sirupsen/logrus"
)

func CleanupLocalContainer(name string) error {
	containers, err := cr.SearchContainerByFilter(map[string]string{"name": "^/" + regexp.QuoteMeta(name) + "$"})
	if err != nil {
		return err
	}
	for _, container := range containers {
		if err := cr.StopAndRemoveContainer(container.ID); err != nil {
			return err
		}
	}
	return nil
}

func CleanupChallengeContainers(chall *database.Challenge) error {
	if chall.Instanced || !IsContainerIdValid(chall.ContainerId) {
		return nil
	}
	owner := chall.ContainerId
	local := cfg.Cfg.UseLocalDockerDaemon(chall.ServerDeployed)
	server := cfg.Cfg.AvailableServers[chall.ServerDeployed]
	var err error
	if chall.DeploymentType == core.DEPLOYMENT_TYPES["docker_compose"] {
		owner = utils.ProjectNameNotInstanced(chall.Name)
		if local {
			err = cr.ComposeDownProject(owner)
		} else {
			err = remoteManager.ComposeDownProjectRemote(owner, server)
		}
	} else if local {
		err = cr.StopAndRemoveContainer(owner)
	} else {
		err = remoteManager.StopAndRemoveContainerRemote(owner, server)
	}
	if err != nil {
		return err
	}
	if err := cache.FreeContainerPortsOnHost(chall.ServerDeployed, owner); err != nil {
		return err
	}
	return database.UpdateChallenge(chall, map[string]any{"ContainerId": GetTempContainerId(chall.Name)})
}

func CleanupChallengeImage(chall *database.Challenge) error {
	if cfg.Cfg.UseLocalDockerDaemon(chall.ServerDeployed) {
		err := cr.RemoveImage(chall.ImageId)
		if err != nil {
			log.Errorf("Error while cleaning up image with id %s", chall.ImageId)
			return err
		}
	} else {
		server := cfg.Cfg.AvailableServers[chall.ServerDeployed]
		err := remoteManager.RemoveImageRemote(chall.ImageId, server)
		if err != nil {
			log.Errorf("Error while cleaning up image on remote %s with id %s", chall.ServerDeployed, chall.ImageId)
			return err
		}
	}

	return database.UpdateChallenge(chall, map[string]any{"ImageId": GetTempImageId(chall.Name)})
}

func CleanupChallengeIfExist(config cfg.BeastChallengeConfig) error {
	chall, found, err := database.FindFirstChallengeEntry("name", config.Challenge.Metadata.Name)
	if err != nil {
		log.Errorf("Error while database query for challenge %s", config.Challenge.Metadata.Name)
		return err
	}

	if !found {
		log.Info("No such challenge exist in the database")
		return nil
	}

	err = CleanupChallengeContainers(&chall)
	if err != nil {
		return fmt.Errorf("Error while cleaning up the container : %v", err)
	}

	if !IsImageIdValid(chall.ImageId) {
		log.Warn("Looks like we don't have the image ID in database for challenge, Nothing to remove")
		return nil
	}
	err = CleanupChallengeImage(&chall)
	return err
}
