package config

import (
	"github.com/sdslabs/beastv4/core"
)

func GetAvailableChallengeTypes() []string {
	return core.AVAILABLE_CHALLENGE_TYPES
}
