package manager

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
)

func TestLifecycleHealthCycleSkipsWorkAfterCancellation(t *testing.T) {
	// No database/config is initialized: a cancelled cycle must not touch them.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runHealthCheckCycleContext(ctx, 1)
	if _, err := healthTCPProbe(ctx, "192.0.2.1", 80); err == nil {
		t.Fatal("cancelled TCP probe succeeded")
	}
	if _, err := healthSSHClient(ctx, config.AvailableServer{}); err != context.Canceled {
		t.Fatalf("cancelled SSH probe = %v", err)
	}
}

func TestLifecycleContainerProbeCancelsInFlightHTTP(t *testing.T) {
	entered := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-r.Context().Done()
		select {
		case cancelled <- struct{}{}:
		default:
		}
	}))
	defer server.Close()
	t.Setenv("DOCKER_HOST", server.URL)
	t.Setenv("DOCKER_API_VERSION", "1.41")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	previous := config.Cfg
	config.Cfg = &config.BeastConfig{AvailableServers: map[string]config.AvailableServer{
		"local": {Host: "127.0.0.1", Active: true},
	}}
	defer func() { config.Cfg = previous }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- containerProberContext(ctx, database.Challenge{ServerDeployed: "local", ContainerId: "test"})
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("probe returned before HTTP call: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("probe never reached HTTP endpoint")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled probe succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight HTTP probe did not cancel")
	}
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("HTTP endpoint did not observe cancellation")
	}
}
