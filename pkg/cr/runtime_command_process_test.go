//go:build unix

package cr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRuntimeCommandTimeoutKillsDescendants(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "late-marker")
	start := time.Now()
	_, err := runRuntimeCommand("sh", []string{"-c", `(sleep 1; echo survived > "$1") & wait`, "sh", marker}, runtimeCommandOptions{timeout: 150 * time.Millisecond})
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
