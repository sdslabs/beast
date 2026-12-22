package api

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sdslabs/beastv4/pkg/sse"
)

func TestLifecycleShutdownSignalsSSEBeforeDrain(t *testing.T) {
	sse.Init()
	defer sse.Shutdown()
	router := gin.New()
	router.GET("/stream", streamNotification)
	lifecycle := newHTTPLifecycle()
	server := httptest.NewServer(lifecycle.wrap(router))
	defer server.Close()
	response, err := server.Client().Get(server.URL + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if _, err := bufio.NewReader(response.Body).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	// An open, idle SSE connection must not consume the drain deadline.
	if err := lifecycle.shutdown(server.Config, time.Second); err != nil {
		t.Fatalf("SSE prevented graceful drain: %v", err)
	}
}

func TestLifecycleShutdownClosesConnectionsAndJoinsHandlers(t *testing.T) {
	entered := make(chan struct{})
	exited := make(chan struct{})
	release := make(chan struct{})
	lifecycle := newHTTPLifecycle()
	server := httptest.NewServer(lifecycle.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		<-release // Model cleanup that still needs shared dependencies.
		close(exited)
	})))
	defer server.Close()
	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		response, err := server.Client().Get(server.URL)
		if err == nil {
			_, _ = io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
		}
	}()
	<-entered
	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- lifecycle.shutdown(server.Config, 25*time.Millisecond) }()
	select {
	case <-requestDone: // Forced close terminates the connection.
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("active connection was not closed")
	}
	select {
	case err := <-shutdownDone:
		close(release)
		t.Fatalf("shutdown returned before handler cleanup: %v", err)
	default:
	}
	close(release)
	select {
	case err := <-shutdownDone:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("shutdown error = %v, want deadline exceeded", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown did not join released handler")
	}
	select {
	case <-exited:
	default:
		t.Fatal("handler was not joined")
	}
	recorder := httptest.NewRecorder()
	lifecycle.wrap(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("handler started after drain")
	})).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("late request status = %d", recorder.Code)
	}
}
