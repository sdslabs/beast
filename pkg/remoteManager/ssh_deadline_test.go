package remoteManager

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/sdslabs/beastv4/core/config"
	"golang.org/x/crypto/ssh"
)

func TestSSHHandshakeCancellation(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		name := "cancel"
		if deadline {
			name = "deadline"
		}
		t.Run(name, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			accepted := make(chan net.Conn, 1)
			go func() {
				connection, err := listener.Accept()
				if err == nil {
					accepted <- connection
				}
			}()
			ctx, cancel := context.WithCancel(context.Background())
			if deadline {
				cancel()
				ctx, cancel = context.WithTimeout(context.Background(), 150*time.Millisecond)
			}
			defer cancel()
			result := make(chan error, 1)
			go func() {
				_, err := dialSSHContext(ctx, listener.Addr().String(), &ssh.ClientConfig{
					User: "test", HostKeyCallback: ssh.FixedHostKey(nil), Timeout: time.Second,
				})
				result <- err
			}()
			select {
			case connection := <-accepted:
				defer connection.Close() // Never send an SSH banner: handshake must unblock.
			case <-time.After(3 * time.Second):
				t.Fatal("client did not connect")
			}
			if !deadline {
				cancel()
			}
			select {
			case err := <-result:
				want := context.Canceled
				if deadline {
					want = context.DeadlineExceeded
				}
				if !errors.Is(err, want) {
					t.Fatalf("handshake error = %v, want %v", err, want)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("SSH handshake ignored cancellation")
			}
		})
	}
}

func TestCreateSSHClientContextAlreadyCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := CreateSSHClientContext(ctx, config.AvailableServer{Active: true})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation before SSH setup, got %v", err)
	}
}
