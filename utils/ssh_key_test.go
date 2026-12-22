package utils

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestNormalizeSSHPublicKey(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	for _, input := range []string{want, "  " + want + " player@laptop\n", want + " it's $(id) `id`"} {
		if got, err := NormalizeSSHPublicKey(input); err != nil || got != want {
			t.Errorf("NormalizeSSHPublicKey(%q) = %q, %v", input, got, err)
		}
	}

	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	certificate := &ssh.Certificate{Key: key, CertType: ssh.UserCert, ValidBefore: ssh.CertTimeInfinity}
	if err := certificate.SignCert(rand.Reader, signer); err != nil {
		t.Fatal(err)
	}
	for name, input := range map[string]string{
		"empty":       " \n",
		"garbage":     "not a key",
		"private key": "-----BEGIN OPENSSH PRIVATE KEY-----",
		"two keys":    want + "\n" + want,
		"comment":     "# comment\n" + want,
		"null byte":   want + " a\x00b",
		"options":     `command="id" ` + want,
		"flag option": "no-pty " + want,
		"too long":    want + " " + strings.Repeat("a", maxSSHPublicKeyBytes),
		"certificate": string(ssh.MarshalAuthorizedKey(certificate)),
	} {
		if got, err := NormalizeSSHPublicKey(input); err == nil {
			t.Errorf("%s: accepted as %q", name, got)
		}
	}
}
