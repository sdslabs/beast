package utils

import (
	"bytes"
	"errors"
	"fmt"
	"net/mail"
	"strings"

	"golang.org/x/crypto/ssh"
)

// ValidateEmail checks whether email is a valid bare email address format.
// It rejects empty strings, whitespace, display-name formats (e.g. "Name <a@b.com>"),
// and domains without valid dot-separated labels.
func ValidateEmail(email string) error {
	if email == "" {
		return errors.New("email cannot be empty")
	}

	if strings.ContainsAny(email, " \t\r\n") {
		return errors.New("email must not contain whitespace")
	}

	if len(email) > 254 {
		return errors.New("email exceeds maximum length of 254 characters")
	}

	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return errors.New("invalid email address format")
	}

	parts := strings.Split(email, "@")
	if len(parts) != 2 {
		return errors.New("invalid email address format")
	}

	local, domain := parts[0], parts[1]
	if local == "" || len(local) > 64 {
		return errors.New("invalid email local part")
	}

	if domain == "" || len(domain) > 253 || !strings.Contains(domain, ".") {
		return errors.New("invalid email domain")
	}

	labels := strings.Split(domain, ".")
	for _, label := range labels {
		if !isValidDomainLabel(label) {
			return errors.New("invalid email domain label")
		}
	}

	return nil
}

func isValidDomainLabel(label string) bool {
	if len(label) == 0 || len(label) > 63 {
		return false
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if isAlphaNum {
			continue
		}
		if c == '-' && i > 0 && i < len(label)-1 {
			continue
		}
		return false
	}
	return true
}

// ValidateSSHPublicKey checks whether sshKey is a single valid OpenSSH public key
// in authorized_keys format, rejecting multiline values and embedded authorized_keys options.
func ValidateSSHPublicKey(sshKey string) error {
	trimmed := strings.TrimSpace(sshKey)
	if trimmed == "" {
		return errors.New("SSH public key cannot be empty")
	}

	if strings.ContainsAny(trimmed, "\r\n") {
		return errors.New("SSH public key must be a single line")
	}

	pubKey, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(trimmed))
	if err != nil {
		return fmt.Errorf("invalid SSH public key: %w", err)
	}

	if pubKey == nil {
		return errors.New("invalid SSH public key: empty key")
	}

	if len(options) > 0 {
		return errors.New("SSH public key must not contain authorized_keys options")
	}

	if len(bytes.TrimSpace(rest)) > 0 {
		return errors.New("SSH public key must contain only a single key")
	}

	return nil
}
