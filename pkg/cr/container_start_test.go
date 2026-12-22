package cr

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/errdefs"
)

func TestStartRollbackUsesFreshBoundedContext(t *testing.T) {
	startErr := context.DeadlineExceeded
	id, err := rollbackFailedContainerStart("created-id", startErr, func(ctx context.Context, id string, options types.ContainerRemoveOptions) error {
		if ctx.Err() != nil {
			t.Fatalf("rollback inherited expired context: %v", ctx.Err())
		}
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > dockerAPIRequestTimeout {
			t.Fatalf("rollback context is not bounded: %v", deadline)
		}
		if id != "created-id" || !options.Force {
			t.Fatalf("incorrect removal: %q %+v", id, options)
		}
		return nil
	})
	if id != "" || !errors.Is(err, startErr) {
		t.Fatalf("confirmed rollback: id=%q error=%v", id, err)
	}
}

func TestStartRollbackRetainsIdentityOnUncertainCleanup(t *testing.T) {
	cleanupErr := errors.New("daemon unavailable")
	id, err := rollbackFailedContainerStart("created-id", context.DeadlineExceeded, func(context.Context, string, types.ContainerRemoveOptions) error {
		return cleanupErr
	})
	var rollbackErr *ContainerStartCleanupError
	if id != "created-id" || !errors.As(err, &rollbackErr) || rollbackErr.ContainerID != id {
		t.Fatalf("lost uncertain runtime identity: id=%q error=%v", id, err)
	}
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, cleanupErr) {
		t.Fatalf("lost start/cleanup cause: %v", err)
	}
}

func TestStartRollbackNotFoundConfirmsRemoval(t *testing.T) {
	id, err := rollbackFailedContainerStart("created-id", context.DeadlineExceeded, func(context.Context, string, types.ContainerRemoveOptions) error {
		return errdefs.NotFound(errors.New("gone"))
	})
	if id != "" || err != context.DeadlineExceeded {
		t.Fatalf("not-found rollback: id=%q error=%v", id, err)
	}
}
