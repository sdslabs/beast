package remoteManager

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/sdslabs/beastv4/pkg/cr"
	"golang.org/x/crypto/ssh"
)

// startWorker serves SSH on loopback and runs each command locally with
// binDir first in PATH, which stands in for a worker.
func startWorker(t *testing.T, binDir string) sshConnector {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	serverConfig := &ssh.ServerConfig{NoClientAuth: true}
	serverConfig.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go serveWorker(connection, serverConfig, binDir)
		}
	}()
	return func(ctx context.Context) (*ssh.Client, error) {
		return dialSSHContext(ctx, listener.Addr().String(), &ssh.ClientConfig{
			User: "test", HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()), Timeout: 5 * time.Second,
		})
	}
}

func serveWorker(connection net.Conn, config *ssh.ServerConfig, binDir string) {
	server, channels, requests, err := ssh.NewServerConn(connection, config)
	if err != nil {
		return
	}
	defer server.Close()
	go ssh.DiscardRequests(requests)
	for newChannel := range channels {
		channel, requests, err := newChannel.Accept()
		if err != nil {
			return
		}
		go func() {
			for request := range requests {
				if request.Type != "exec" {
					_ = request.Reply(false, nil)
					continue
				}
				var payload struct{ Command string }
				_ = ssh.Unmarshal(request.Payload, &payload)
				_ = request.Reply(true, nil)
				command := exec.Command("sh", "-c", payload.Command)
				command.Env = append(os.Environ(), "PATH="+binDir+":"+os.Getenv("PATH"))
				command.Stdout, command.Stderr = channel, channel.Stderr()
				_ = command.Run()
				if command.ProcessState.ExitCode() == 99 { // Simulates a lost connection.
					_ = server.Close()
					return
				}
				status := struct{ Status uint32 }{uint32(command.ProcessState.ExitCode())}
				_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(status))
				_ = channel.Close()
			}
		}()
	}
}

func fakeDocker(t *testing.T, onRun string) (binDir, logFile string) {
	t.Helper()
	binDir = t.TempDir()
	logFile = filepath.Join(binDir, "log")
	script := "#!/bin/sh\necho \"$*\" >> '" + logFile + "'\ncase \"$1\" in run) " + onRun + ";; rm) exit 0;; esac\n"
	if err := os.WriteFile(filepath.Join(binDir, "docker"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return binDir, logFile
}

func TestRunCheckerOverSSH(t *testing.T) {
	for _, test := range []struct {
		name, onRun string
		exitCode    int
		wantError   string
		removed     bool
	}{
		{"pass", "echo out; echo err >&2; exit 0", 0, "", false},
		{"fail", "exit 3", 3, "", false},
		{"not runnable", "echo no image >&2; exit 125", 125, "no image", false},
		{"noisy", "head -c 9000000 /dev/zero; exit 4", 4, "", false},
		{"timeout", "exec sleep 30", cr.CheckerTimeoutExitCode, "", true},
		{"killed", "exit 137", cr.CheckerTimeoutExitCode, "", true},
		{"connection lost", "exec sh -c 'exit 99'", 0, "run checker", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			binDir, logFile := fakeDocker(t, test.onRun)
			result, err := runCheckerOver(startWorker(t, binDir), cr.CheckerConfig{
				ImageID: "image", InstanceID: "abc", Network: "net", Timeout: 2 * time.Second,
			})
			if (err != nil) != (test.wantError != "") || (err != nil && !strings.Contains(err.Error(), test.wantError)) {
				t.Fatalf("error = %v, want %q", err, test.wantError)
			}
			if result.ExitCode != test.exitCode {
				t.Fatalf("exit code = %d, want %d", result.ExitCode, test.exitCode)
			}
			if test.name == "noisy" && (!result.Truncated || len(result.Stdout) != cr.CheckerOutputLimit/2) {
				t.Fatalf("output was not capped: %d bytes", len(result.Stdout))
			}
			if test.name == "pass" && (result.Stdout != "out\n" || result.Stderr != "err\n") {
				t.Fatalf("unexpected output %+v", result)
			}
			log, _ := os.ReadFile(logFile)
			if strings.Contains(string(log), "rm --force beast-checker-abc-") != test.removed {
				t.Fatalf("removed = %v expected, commands:\n%s", test.removed, log)
			}
		})
	}
}

func TestRunCheckerReportsUnreachableWorker(t *testing.T) {
	calls := 0
	_, err := runCheckerOver(func(context.Context) (*ssh.Client, error) {
		calls++
		return nil, errors.New("no route")
	}, cr.CheckerConfig{ImageID: "image", InstanceID: "abc", Network: "net", Timeout: time.Second})
	if err == nil || !strings.Contains(err.Error(), "no route") || calls != 1 {
		t.Fatalf("error = %v after %d connections", err, calls)
	}
}

func TestSecurityArguments(t *testing.T) {
	want := []string{"--cap-drop", "ALL", "--security-opt", "no-new-privileges=true"}
	if got := securityArguments(cr.CreateContainerConfig{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("default arguments changed: %v", got)
	}
	want = []string{"--cap-drop", "ALL", "--cap-add", "SETUID", "--cap-add", "KILL"}
	got := securityArguments(cr.CreateContainerConfig{CapAdd: []string{"SETUID", "KILL"}, AllowPrivilegeEscalation: true})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("relaxed arguments = %v, want %v", got, want)
	}
}
