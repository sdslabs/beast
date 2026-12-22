package cr

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestExecCancellationClosesAttachmentAndReportsUnterminatedCommand(t *testing.T) {
	attached := make(chan struct{})
	closed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch {
		case strings.HasSuffix(request.URL.Path, "/containers/container-id/exec"):
			writer.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(writer, `{"Id":"exec-id"}`)
		case strings.HasSuffix(request.URL.Path, "/exec/exec-id/start"):
			connection, buffer, err := writer.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer connection.Close()
			_, _ = buffer.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
			_ = buffer.Flush()
			close(attached)
			_, _ = io.Copy(io.Discard, connection)
			close(closed)
		default:
			t.Errorf("unexpected Docker request: %s %s", request.Method, request.URL.Path)
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(server.URL, "http://"))
	t.Setenv("DOCKER_API_VERSION", "1.41")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := ExecContainer(ctx, "container-id", []string{"sleep", "60"}, 1024)
		result <- err
	}()
	select {
	case <-attached:
	case err := <-result:
		t.Fatalf("exec ended before attachment: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("exec did not attach")
	}
	cancel()
	select {
	case err := <-result:
		var attachmentErr *ExecAttachmentError
		if !errors.Is(err, context.Canceled) || !errors.As(err, &attachmentErr) {
			t.Fatalf("expected explicit attachment-only cancellation, got %v", err)
		}
		if attachmentErr.ContainerID != "container-id" || attachmentErr.ExecID != "exec-id" {
			t.Fatalf("lost exec identity: %+v", attachmentErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("attachment ignored cancellation")
	}
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("Docker attachment was not closed")
	}
}
