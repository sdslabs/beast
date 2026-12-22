package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/pkg/auth"
	"github.com/sdslabs/beastv4/pkg/cr"
	"gorm.io/gorm"
)

func TestExecErrorsDoNotClaimCommandTermination(t *testing.T) {
	for _, test := range []struct {
		err    error
		status int
	}{
		{context.DeadlineExceeded, http.StatusGatewayTimeout},
		{fmt.Errorf("remote transport: %w", context.DeadlineExceeded), http.StatusGatewayTimeout},
		{&cr.ExecAttachmentError{Err: context.DeadlineExceeded}, http.StatusGatewayTimeout},
		{&cr.ExecAttachmentError{Err: errors.New("lost attachment")}, http.StatusBadGateway},
		{context.Canceled, http.StatusBadGateway},
		{errors.New("remote connection failed"), http.StatusBadGateway},
	} {
		status, message := execErrorResponse(test.err)
		if status != test.status || !strings.Contains(message, "attachment") || !strings.Contains(message, "command may continue running") {
			t.Fatalf("error %v: status=%d message=%q", test.err, status, message)
		}
	}
}

func TestExecChallengeRequestValidation(t *testing.T) {
	tests := []ExecChallengeRequest{
		{},
		{Command: []string{""}},
		{Command: []string{"echo", string([]byte{'a', 0, 'b'})}},
		{Command: []string{"echo"}, TimeoutSeconds: maxExecTimeout + 1},
		{Command: []string{strings.Repeat("a", maxExecArgumentBytes+1)}},
	}
	for _, request := range tests {
		if err := request.validate(); err == nil {
			t.Fatalf("expected invalid request: %+v", request)
		}
	}

	valid := ExecChallengeRequest{Command: []string{"sh", "-lc", "id"}}
	if err := valid.validate(); err != nil {
		t.Fatal(err)
	}
	if valid.TimeoutSeconds != defaultExecTimeout {
		t.Fatalf("default timeout = %d", valid.TimeoutSeconds)
	}
}

func TestUserCanExecChallenge(t *testing.T) {
	challenge := database.Challenge{AuthorID: 1}
	if !userCanExecChallenge(database.User{Model: gorm.Model{ID: 1}, AuthModel: auth.AuthModel{Role: core.USER_ROLES["author"]}}, challenge, false) {
		t.Fatal("challenge author was denied")
	}
	if !userCanExecChallenge(database.User{Model: gorm.Model{ID: 2}, AuthModel: auth.AuthModel{Role: core.USER_ROLES["maintainer"]}}, challenge, true) {
		t.Fatal("challenge maintainer was denied")
	}
	if userCanExecChallenge(database.User{Model: gorm.Model{ID: 3}, AuthModel: auth.AuthModel{Role: core.USER_ROLES["contestant"]}}, challenge, true) {
		t.Fatal("contestant was allowed")
	}
}
