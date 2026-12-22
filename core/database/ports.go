package database

import (
	"errors"
	"fmt"

	"github.com/sdslabs/beastv4/core"
	"gorm.io/gorm"
)

type Port struct {
	gorm.Model

	ChallengeID uint   `gorm:"not null"`
	Server      string `gorm:"not null;default:'';uniqueIndex:idx_ports_server_port"`
	PortNo      uint32 `gorm:"not null;uniqueIndex:idx_ports_server_port"`
}

// RecordDeployment replaces a shared runtime and its advertised ports together.
func RecordDeployment(challenge *Challenge, containerID, deploymentType string, ports []uint32) error {
	if challenge.ID == 0 {
		return errors.New("persisted challenge required")
	}
	DBMux.Lock()
	defer DBMux.Unlock()
	status := core.DEPLOY_STATUS["deployed"]
	if containerID == "" {
		status = core.DEPLOY_STATUS["undeployed"]
	}
	return Db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&Challenge{}).Where("id = ?", challenge.ID).Updates(map[string]any{
			"container_id": containerID, "deployment_type": deploymentType, "status": status, "server_deployed": challenge.ServerDeployed,
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		if err := tx.Unscoped().Where("challenge_id = ?", challenge.ID).Delete(&Port{}).Error; err != nil {
			return err
		}
		for _, port := range ports {
			if err := tx.Create(&Port{ChallengeID: challenge.ID, Server: challenge.ServerDeployed, PortNo: port}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func GetAllocatedPorts(challenge Challenge) ([]Port, error) {
	var ports []Port

	DBMux.RLock()
	defer DBMux.RUnlock()

	if err := Db.Model(&challenge).Association("Ports").Find(&ports); err != nil {
		return nil, fmt.Errorf("error while searching port for challenge : %s", err)
	}

	return ports, nil
}

func DeleteRelatedPorts(portList []Port) error {
	if len(portList) == 0 {
		return nil
	}
	ids := make([]uint, 0, len(portList))
	for _, port := range portList {
		if port.ID == 0 {
			return errors.New("persisted port is required")
		}
		ids = append(ids, port.ID)
	}

	DBMux.Lock()
	defer DBMux.Unlock()

	return Db.Unscoped().Where("id IN ?", ids).Delete(&Port{}).Error
}
