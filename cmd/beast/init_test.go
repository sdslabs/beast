package main

import (
	"slices"
	"testing"
)

func TestBeastRedisACLRulesUseExplicitCommands(t *testing.T) {
	rules := beastRedisACLRules("secret", 3)
	if !slices.Contains(rules, "&__keyevent@3__:expired") {
		t.Fatal("PSUBSCRIBE requires the exact expiry pattern for the selected database")
	}
	if !slices.Contains(rules, "reset") || !slices.Contains(rules, "~beast:*") {
		t.Fatalf("ACL rules do not reset and constrain key access: %v", rules)
	}
	if slices.Contains(rules, "+@all") {
		t.Fatalf("ACL rules grant every Redis command: %v", rules)
	}
	for _, command := range []string{"+eval", "+incr", "+pexpire", "+config|get", "+lrange"} {
		if !slices.Contains(rules, command) {
			t.Errorf("ACL rules omit %s", command)
		}
	}
}
