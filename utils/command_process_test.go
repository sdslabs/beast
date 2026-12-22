//go:build unix

package utils

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestRunCommandTimeoutKillsDescendants(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "late-marker")
	start := time.Now()
	_, err := RunCommand(150*time.Millisecond, nil, "sh", "-c",
		`(sleep 1; echo survived > "$1") & wait`, "sh", marker)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
	time.Sleep(1200 * time.Millisecond)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("descendant survived cancellation: stat error %v", err)
	}
}

func TestRunCommandWaitDelayWithoutCancellation(t *testing.T) {
	start := time.Now()
	_, err := RunCommand(10*time.Second, nil, "sh", "-c", `sleep 2 & exit 0`)
	if !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("expected bounded pipe drain, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 1800*time.Millisecond {
		t.Fatalf("WaitDelay did not bound pipe drain: %s", elapsed)
	}
}

func TestRunCommandBoundsDescendantPipesAfterParentExit(t *testing.T) {
	start := time.Now()
	_, err := RunCommand(150*time.Millisecond, nil, "sh", "-c", `sleep 10 & exit 0`)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("inherited pipes blocked return for %s", elapsed)
	}
}
