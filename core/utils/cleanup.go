package utils

import (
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

func StopSharedRuntime(chall *database.Challenge, purge bool) error {
	if chall.Instanced || (chall.ContainerId == "" && !purge) {
		return nil
	}
	owner := chall.ContainerId
	local := cfg.Cfg.UseLocalDockerDaemon(chall.ServerDeployed)
	server := cfg.Cfg.AvailableServers[chall.ServerDeployed]
	var err error
	if chall.DeploymentType == core.DEPLOYMENT_TYPES["docker_compose"] {
		owner = utils.ProjectNameNotInstanced(chall.Name)
		switch {
		case local && purge:
			err = cr.ComposePurgeProject(owner)
		case local:
			err = cr.ComposeDownProject(owner)
		case purge:
			err = remoteManager.ComposePurgeProjectRemote(owner, server)
		default:
			err = remoteManager.ComposeDownProjectRemote(owner, server)
		}
	} else if owner == "" {
		return nil
	} else if local {
		err = cr.StopAndRemoveContainer(owner)
	} else {
		err = remoteManager.StopAndRemoveContainerRemote(owner, server)
	}
	if err != nil {
		return err
	}
	return cache.FreeContainerPortsOnHost(chall.ServerDeployed, owner)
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

	return database.UpdateChallenge(chall, map[string]any{"ImageId": ""})
}
