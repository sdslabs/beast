package utils

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

const maxSSHPublicKeyBytes = 16 << 10

// NormalizeSSHPublicKey accepts one OpenSSH public key, in the form found in a
// .pub file, and returns it as "<type> <base64>" without its comment.
// authorized_keys options are rejected because they can run commands.
func NormalizeSSHPublicKey(key string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", errors.New("SSH public key cannot be empty")
	}
	if len(key) > maxSSHPublicKeyBytes {
		return "", errors.New("SSH public key is too long")
	}
	if strings.ContainsAny(key, "\r\n\x00") {
		return "", errors.New("SSH public key must be a single line")
	}
	parsed, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(key))
	if err != nil {
		return "", fmt.Errorf("invalid SSH public key: %w", err)
	}
	if len(options) > 0 {
		return "", errors.New("SSH public key must not contain authorized_keys options")
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		return "", errors.New("only one SSH public key is allowed")
	}
	if _, isCertificate := parsed.(*ssh.Certificate); isCertificate || parsed.Type() == ssh.KeyAlgoDSA {
		return "", fmt.Errorf("SSH key type %s is not supported", parsed.Type())
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(parsed))), nil
}
