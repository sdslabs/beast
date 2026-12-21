package cr

import (
	"encoding/hex"
	"errors"
	"strings"
)

// NormalizeImageID stores the complete SHA-256 digest in Beast's 64-byte image fields.
func NormalizeImageID(raw string) (string, error) {
	id := strings.TrimPrefix(strings.TrimSpace(raw), "sha256:")
	if len(id) != 64 {
		return "", errors.New("expected a full Docker image SHA-256 digest")
	}
	if _, err := hex.DecodeString(id); err != nil {
		return "", errors.New("invalid Docker image SHA-256 digest")
	}
	return strings.ToLower(id), nil
}
