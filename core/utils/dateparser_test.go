package utils

import (
	"testing"

	"github.com/sdslabs/beastv4/core/config"
)

func TestCheckTimeOnlyTreatsAnOmittedWindowAsAlwaysOpen(t *testing.T) {
	previous := config.Cfg
	t.Cleanup(func() { config.Cfg = previous })
	config.Cfg = &config.BeastConfig{}
	if err, state := CheckTime(); err != nil || state != 1 {
		t.Fatalf("default configuration blocked submissions: %v, state %d", err, state)
	}
	config.Cfg = &config.BeastConfig{CompetitionInfo: config.CompetitionInfo{
		StartingTime: "malformed",
		EndingTime:   "also malformed",
		TimeZone:     "UTC",
	}}

	if err, state := CheckTime(); err == nil || state != -1 {
		t.Fatalf("expected malformed time error and state -1, got %v and %d", err, state)
	}
}
