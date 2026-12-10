package utils

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func generateTestEd25519PubKey(t *testing.T, comment string) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("create ssh public key: %v", err)
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
	if comment != "" {
		line += " " + comment
	}
	return line
}

func generateTestRSAPubKey(t *testing.T) string {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatalf("create ssh rsa public key: %v", err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
}

func TestValidateEmail(t *testing.T) {
	tests := []struct {
		name    string
		email   string
		wantErr bool
	}{
		{name: "simple email", email: "alice@example.com", wantErr: false},
		{name: "plus addressing", email: "contact+fristonio@sdslabs.co.in", wantErr: false},
		{name: "subdomain", email: "admin@sub.beast.local", wantErr: false},
		{name: "hyphenated domain", email: "user_1@my-domain.org", wantErr: false},
		{name: "empty", email: "", wantErr: true},
		{name: "whitespace only", email: "   ", wantErr: true},
		{name: "leading whitespace", email: " alice@example.com", wantErr: true},
		{name: "trailing newline", email: "alice@example.com\n", wantErr: true},
		{name: "missing at", email: "alice.example.com", wantErr: true},
		{name: "missing local part", email: "@example.com", wantErr: true},
		{name: "missing domain", email: "alice@", wantErr: true},
		{name: "single-label domain", email: "example@local", wantErr: true},
		{name: "leading dot domain", email: "alice@.example.com", wantErr: true},
		{name: "trailing dot domain", email: "alice@example.com.", wantErr: true},
		{name: "double dot domain", email: "alice@example..com", wantErr: true},
		{name: "leading hyphen domain label", email: "alice@-example.com", wantErr: true},
		{name: "display name format rejected", email: "Alice <alice@example.com>", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateEmail(tt.email)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateEmail(%q) error = %v, wantErr %v", tt.email, err, tt.wantErr)
			}
		})
	}
}

func TestValidateSSHPublicKey(t *testing.T) {
	edKey := generateTestEd25519PubKey(t, "alice@example.com")
	edKeyNoComment := generateTestEd25519PubKey(t, "")
	rsaKey := generateTestRSAPubKey(t)

	tests := []struct {
		name    string
		key     string
		wantErr bool
	}{
		{name: "valid ed25519 with comment", key: edKey, wantErr: false},
		{name: "valid ed25519 without comment", key: edKeyNoComment, wantErr: false},
		{name: "valid ed25519 with trailing newline", key: edKey + "\n", wantErr: false},
		{name: "valid rsa key", key: rsaKey, wantErr: false},
		{name: "empty", key: "", wantErr: true},
		{name: "whitespace only", key: "   \n  ", wantErr: true},
		{name: "truncated placeholder key", key: "ssh-rsa AAAAB3NzaC1y", wantErr: true},
		{name: "garbage string", key: "not-an-ssh-key", wantErr: true},
		{name: "multiline multiple keys", key: edKey + "\n" + edKeyNoComment, wantErr: true},
		{name: "embedded authorized_keys command option", key: `command="/bin/sh" ` + edKey, wantErr: true},
		{name: "embedded no-port-forwarding option", key: "no-port-forwarding " + edKey, wantErr: true},
		{name: "private key header", key: "-----BEGIN OPENSSH PRIVATE KEY-----", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSSHPublicKey(tt.key)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateSSHPublicKey(%q) error = %v, wantErr %v", tt.key, err, tt.wantErr)
			}
		})
	}
}
