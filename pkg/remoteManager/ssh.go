package remoteManager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/ioutil"
	"net"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sdslabs/beastv4/core/config"
	log "github.com/sirupsen/logrus"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

const (
	defaultRemoteCommandTimeout = 2 * time.Minute
	remoteBuildTimeout          = 30 * time.Minute
	maxRemoteCommandOutput      = 4 << 20
)

var errRemoteOutputLimit = errors.New("remote command output exceeds limit")

type boundedCommandOutput struct {
	mu       sync.Mutex
	buffer   bytes.Buffer
	limit    int
	exceeded bool
}

func (output *boundedCommandOutput) Write(data []byte) (int, error) {
	output.mu.Lock()
	defer output.mu.Unlock()
	remaining := output.limit - output.buffer.Len()
	if remaining <= 0 {
		output.exceeded = true
		return 0, errRemoteOutputLimit
	}
	if len(data) > remaining {
		_, _ = output.buffer.Write(data[:remaining])
		output.exceeded = true
		return remaining, errRemoteOutputLimit
	}
	return output.buffer.Write(data)
}

func (output *boundedCommandOutput) String() string {
	output.mu.Lock()
	defer output.mu.Unlock()
	return output.buffer.String()
}

type LoadBalancerQueue struct {
	servers []config.AvailableServer
	mu      sync.Mutex
}

var ServerQueue LoadBalancerQueue

var environmentNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type RemoteCommandError struct {
	ExitStatus int
	Output     string
	Err        error
}

func (commandError *RemoteCommandError) Error() string {
	return fmt.Sprintf("remote command exited with status %d: %v", commandError.ExitStatus, commandError.Err)
}

func (commandError *RemoteCommandError) Unwrap() error {
	return commandError.Err
}

// Returns a Queue of all available server to achive Round-Robin load balancing
func NewLoadBalancerQueue() LoadBalancerQueue {
	return LoadBalancerQueue{}
}

// Push adds a server to the queue.
func (q *LoadBalancerQueue) Push(server config.AvailableServer) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.servers = append(q.servers, server)
}

// Pop removes the server from top of queue.
func (q *LoadBalancerQueue) Pop() (config.AvailableServer, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if len(q.servers) == 0 {
		return config.AvailableServer{}, errors.New("queue is empty")
	}

	server := q.servers[0]
	q.servers = q.servers[1:]
	return server, nil
}

// GetNextAvailableInstance returns the next available server for load balancing.
func (q *LoadBalancerQueue) GetNextAvailableInstance() (config.AvailableServer, error) {
	avail_server, err := q.Pop()
	if err != nil {
		return config.AvailableServer{}, err
	}
	q.Push(avail_server)
	return avail_server, nil
}

// Pings the server to check if it is reachable.
func PingServer(server config.AvailableServer) error {
	if !server.Active {
		return fmt.Errorf("server is inactive in config.toml")
	}
	client, err := CreateSSHClient(server)
	if err != nil {
		err = fmt.Errorf("SSH connection to %s failed: %s\n", server.Host, err)
		log.Error(err)
		return err
	}
	defer client.Close()
	log.Printf("SSH ping to %s succeeded!\n", server.Host)
	return nil
}

// Run the command passed as argument on the remote server
func runCommandOnServer(server config.AvailableServer, cmd string, timeout time.Duration) (string, error) {
	if !server.Active {
		return "", fmt.Errorf("server is inactive in config.toml")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	client, err := CreateSSHClientContext(ctx, server)
	if err != nil {
		return "", fmt.Errorf("failed to create client: %w", err)
	}
	defer client.Close()
	stopCancellation := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stopCancellation()
	session, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("failed to create session: %w", sshContextError(ctx, err))
	}
	defer session.Close()

	output := &boundedCommandOutput{limit: maxRemoteCommandOutput}
	session.Stdout = output
	session.Stderr = output
	done := make(chan error, 1)
	go func() {
		done <- session.Run(cmd)
	}()
	var commandErr error
	select {
	case commandErr = <-done:
	case <-ctx.Done():
		_ = session.Close()
		_ = client.Close()
		return output.String(), fmt.Errorf("remote command attachment ended after %s (remote process may still be running): %w", timeout, ctx.Err())
	}
	outputText := output.String()
	if output.exceeded {
		return outputText, errRemoteOutputLimit
	}
	if ctx.Err() != nil {
		return outputText, fmt.Errorf("remote command attachment ended (remote process may still be running): %w", ctx.Err())
	}
	if commandErr != nil {
		exitStatus := -1
		var exitError *ssh.ExitError
		if errors.As(commandErr, &exitError) {
			exitStatus = exitError.ExitStatus()
		}
		return outputText, &RemoteCommandError{ExitStatus: exitStatus, Output: outputText, Err: commandErr}
	}

	log.Debugf("Remote command completed on %s with %d output bytes", server.Host, len(outputText))
	return outputText, nil
}

func RunArgsOnServer(server config.AvailableServer, arguments ...string) (string, error) {
	if len(arguments) == 0 {
		return "", fmt.Errorf("remote command arguments are empty")
	}
	return runCommandOnServer(server, "exec "+shellJoin(arguments), defaultRemoteCommandTimeout)
}

func RunArgsInDirOnServer(server config.AvailableServer, directory string, arguments ...string) (string, error) {
	if directory == "" || len(arguments) == 0 {
		return "", fmt.Errorf("remote directory and command arguments are required")
	}
	command := "cd -- " + shellQuote(directory) + " && exec " + shellJoin(arguments)
	return runCommandOnServer(server, command, remoteBuildTimeout)
}

func RunArgsWithEnvOnServer(server config.AvailableServer, environment map[string]string, arguments ...string) (string, error) {
	if len(arguments) == 0 {
		return "", fmt.Errorf("remote command arguments are empty")
	}
	keys := make([]string, 0, len(environment))
	for key := range environment {
		if !environmentNamePattern.MatchString(key) {
			return "", fmt.Errorf("invalid environment variable name %q", key)
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	assignments := make([]string, 0, len(keys))
	for _, key := range keys {
		assignments = append(assignments, key+"="+shellQuote(environment[key]))
	}
	command := strings.Join(assignments, " ")
	if command != "" {
		command += " "
	}
	command += "exec " + shellJoin(arguments)
	return runCommandOnServer(server, command, defaultRemoteCommandTimeout)
}

// Creates an SSH client to connect to the remote server.
func CreateSSHClient(remoteServer config.AvailableServer) (*ssh.Client, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return CreateSSHClientContext(ctx, remoteServer)
}

// CreateSSHClientContext bounds TCP dialing and the entire SSH handshake.
func CreateSSHClientContext(ctx context.Context, remoteServer config.AvailableServer) (*ssh.Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !remoteServer.Active {
		return nil, fmt.Errorf("server is inactive in config.toml")
	}
	hostKeyCallback, err := knownhosts.New(remoteServer.KnownHostsFile)
	if err != nil {
		return nil, fmt.Errorf("load known_hosts file: %s", err)
	}
	key, err := ioutil.ReadFile(remoteServer.SSHKeyPath)
	if err != nil {
		return nil, fmt.Errorf("unable to read private key: %s", err)
	}

	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("unable to parse private key: %s", err)
	}
	config := &ssh.ClientConfig{
		User: remoteServer.Username,
		Auth: []ssh.AuthMethod{
			ssh.PublicKeys(signer),
		},
		HostKeyCallback: hostKeyCallback,
		Timeout:         10 * time.Second,
	}

	return dialSSHContext(ctx, net.JoinHostPort(remoteServer.Host, "22"), config)
}

func sshContextError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return err
}

func dialSSHContext(ctx context.Context, address string, config *ssh.ClientConfig) (*ssh.Client, error) {
	connection, err := (&net.Dialer{Timeout: config.Timeout}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("dial SSH: %w", sshContextError(ctx, err))
	}
	stopCancellation := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stopCancellation()
	// A socket deadline also covers blocked handshake reads and writes.
	if deadline, ok := ctx.Deadline(); ok {
		if err := connection.SetDeadline(deadline); err != nil {
			_ = connection.Close()
			return nil, err
		}
	}
	sshConnection, channels, requests, err := ssh.NewClientConn(connection, address, config)
	if err != nil {
		_ = connection.Close()
		return nil, fmt.Errorf("SSH handshake: %w", sshContextError(ctx, err))
	}
	if err := ctx.Err(); err != nil {
		_ = sshConnection.Close()
		return nil, err
	}
	if err := connection.SetDeadline(time.Time{}); err != nil {
		_ = sshConnection.Close()
		return nil, err
	}
	return ssh.NewClient(sshConnection, channels, requests), nil
}
