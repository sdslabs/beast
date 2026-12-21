package utils

import (
	"github.com/sdslabs/beastv4/core/cache"
	log "github.com/sirupsen/logrus"
)

func FreePortsOnHost(serverDeployed string, ports []uint32) {
	for _, port := range ports {
		if err := cache.FreePortOnHost(serverDeployed, port); err != nil {
			log.Warnf("Failed to free port %d for host %s: %v", port, serverDeployed, err)
		}
	}
}
