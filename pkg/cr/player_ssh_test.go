package cr

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestPlayerSSHCommandKeepsKeyOutOfScript(t *testing.T) {
	key := `ssh-ed25519 AAAA it's"$(touch /pwned)";`
	command, err := PlayerSSHCommand(key + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if command[len(command)-1] != key || strings.Contains(command[2], "AAAA") {
		t.Fatalf("key must be a separate argument: %q", command)
	}
	for _, key := range []string{"", " \n", "ssh-ed25519 AAAA\nssh-ed25519 BBBB", "ssh-ed25519 AAAA\rx"} {
		if _, err := PlayerSSHCommand(key); err == nil {
			t.Errorf("accepted key %q", key)
		}
	}
}

func TestComposeServiceContainer(t *testing.T) {
	id := strings.Repeat("a", 64)
	for _, test := range []struct{ output, want string }{
		{id + "\n", id[:12]},
		{"", ""},
		{id + "\n" + id + "\n", ""},
		{"short\n", ""},
	} {
		var arguments []string
		got, err := ComposeServiceContainerWith(func(args ...string) (string, error) {
			arguments = args
			return test.output, nil
		}, "project", "ssh")
		if got != test.want || (err == nil) != (test.want != "") {
			t.Errorf("%q: got %q, %v", test.output, got, err)
		}
		if joined := strings.Join(arguments, " "); !strings.Contains(joined, "compose.project=project") || !strings.Contains(joined, "compose.service=ssh") {
			t.Errorf("unexpected filters: %s", joined)
		}
	}
}

// Needs an image like those in _examples/sad-*: sshd, sudo and a beast user.
func TestPlayerSSHIntegration(t *testing.T) {
	image := os.Getenv("BEAST_TEST_SSH_IMAGE")
	if os.Getenv("BEAST_TEST_DOCKER") != "1" || image == "" {
		t.Skip("set BEAST_TEST_DOCKER=1 and BEAST_TEST_SSH_IMAGE to test player SSH")
	}
	capabilities := []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "SETUID", "SETGID", "KILL", "NET_BIND_SERVICE", "SYS_CHROOT", "AUDIT_WRITE"}
	id, err := CreateContainerFromImage(&CreateContainerConfig{
		ImageId: image, ContainerName: fmt.Sprintf("beast-v2test-ssh-%d", time.Now().UnixNano()), ChallengeName: "v2test",
		CPUShares: 512, CPUsLimit: 0.5, Memory: 256 << 20, PidsLimit: 100,
		CapAdd: capabilities, AllowPrivilegeEscalation: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = StopAndRemoveContainer(id) }()

	keyFile := t.TempDir() + "/key"
	if output, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", keyFile, "-C", "it's $(a) \"test\"").CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v: %s", err, output)
	}
	key, err := os.ReadFile(keyFile + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	// A second key and a second start must both work.
	for _, publicKey := range []string{"ssh-ed25519 AAAAother", string(key)} {
		if err := StartPlayerSSH(id, publicKey); err != nil {
			t.Fatal(err)
		}
	}
	address, err := exec.Command("docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", id).Output()
	if err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command("ssh", "-F", "none", "-i", keyFile, "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile=/dev/null", "beast@"+strings.TrimSpace(string(address)),
		"sudo -n id -u; stat -c '%a %U:%G' .ssh .ssh/authorized_keys; wc -l < .ssh/authorized_keys").Output()
	if want := "0\n700 beast:beast-grp\n600 beast:beast-grp\n2\n"; err != nil || string(output) != want {
		t.Fatalf("player session: %v: %q, want %q", err, output, want)
	}
}
