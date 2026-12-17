package database

import (
	"strings"
	"testing"

	"github.com/sdslabs/beastv4/core"
)

func TestRenderSSHLoginScriptValidation(t *testing.T) {
	user := &User{Name: "alice"}
	validCID := "0123456789abcdef0123456789abcdef"

	t.Run("valid challenge and container ID", func(t *testing.T) {
		script, err := renderSSHLoginScript(user, []Challenge{
			{Name: "web-chall_01", ContainerId: validCID},
		})
		if err != nil {
			t.Fatalf("expected valid script rendering, got error: %v", err)
		}
		out := string(script)
		if !strings.Contains(out, `"web-chall_01")`) {
			t.Fatalf("expected challenge case entry in script:\n%s", out)
		}
		if !strings.Contains(out, "exec docker_enter "+validCID) {
			t.Fatalf("expected docker_enter with container ID in script:\n%s", out)
		}
	})

	t.Run("skips undeployed temp placeholder container ID", func(t *testing.T) {
		script, err := renderSSHLoginScript(user, []Challenge{
			{Name: "static-chall", ContainerId: core.CONTAINER_NA + "_static-chall"},
			{Name: "deployed-chall", ContainerId: validCID},
		})
		if err != nil {
			t.Fatalf("expected placeholder container ID to be skipped, got error: %v", err)
		}
		out := string(script)
		if strings.Contains(out, core.CONTAINER_NA) {
			t.Fatalf("did not expect placeholder container ID in script:\n%s", out)
		}
		if !strings.Contains(out, `"deployed-chall")`) {
			t.Fatalf("expected deployed challenge in script:\n%s", out)
		}
	})

	t.Run("refuses invalid challenge names", func(t *testing.T) {
		badNames := []string{
			"",
			`foo";id;#`,
			`foo$(id)`,
			"foo`id`",
			"foo/bar",
			"..",
			"foo..bar",
			"foo bar",
			"foo\nbar",
			"-bad",
		}
		for _, name := range badNames {
			_, err := renderSSHLoginScript(user, []Challenge{
				{Name: name, ContainerId: validCID},
			})
			if err == nil {
				t.Fatalf("expected error for invalid challenge name %q", name)
			}
		}
	})

	t.Run("refuses invalid container IDs", func(t *testing.T) {
		badIDs := []string{
			"",
			"short",
			"not-hex-123456",
			validCID + ";id",
			validCID + " $(id)",
			validCID + "\nid",
		}
		for _, cid := range badIDs {
			_, err := renderSSHLoginScript(user, []Challenge{
				{Name: "valid-chall", ContainerId: cid},
			})
			if err == nil {
				t.Fatalf("expected error for invalid container ID %q", cid)
			}
		}
	})

	t.Run("sanitizes newlines in user name comment", func(t *testing.T) {
		evilUser := &User{Name: "alice\nid\n#"}
		script, err := renderSSHLoginScript(evilUser, []Challenge{
			{Name: "valid-chall", ContainerId: validCID},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		out := string(script)
		if strings.Contains(out, "alice\nid") {
			t.Fatalf("expected newlines stripped from user comment, got:\n%s", out)
		}
	})
}

func TestChallengeWriteValidation(t *testing.T) {
	validCID := "0123456789abcdef0123456789abcdef"

	if err := CreateChallengeEntry(&Challenge{Name: `foo";id;#`, ContainerId: validCID}); err == nil {
		t.Fatalf("expected CreateChallengeEntry to reject invalid challenge name")
	}
	if err := CreateChallengeEntry(&Challenge{Name: "valid-chall", ContainerId: "bad;id"}); err == nil {
		t.Fatalf("expected CreateChallengeEntry to reject invalid container ID")
	}
	if err := UpdateChallenge(&Challenge{}, map[string]interface{}{"name": `foo$(id)`}); err == nil {
		t.Fatalf("expected UpdateChallenge to reject invalid challenge name")
	}
	if err := UpdateChallenge(&Challenge{}, map[string]interface{}{"ContainerId": "not-hex"}); err == nil {
		t.Fatalf("expected UpdateChallenge to reject invalid container ID")
	}
	if err := BatchUpdateChallenge(map[string]interface{}{"name": "x"}, Challenge{Name: "foo/bar"}); err == nil {
		t.Fatalf("expected BatchUpdateChallenge to reject invalid challenge name")
	}
}
