package cr

import (
	"strings"
	"testing"
)

func TestNormalizeImageID(t *testing.T) {
	id := strings.Repeat("ab", 32)
	for _, input := range []string{id, "sha256:" + id + "\n"} {
		if got, err := NormalizeImageID(input); err != nil || got != id {
			t.Fatalf("digest = %q, error = %v", got, err)
		}
	}
	for _, input := range []string{"", id[:12], id + "\n" + id, strings.Repeat("z", 64)} {
		if _, err := NormalizeImageID(input); err == nil {
			t.Errorf("accepted invalid image ID %q", input)
		}
	}
}
