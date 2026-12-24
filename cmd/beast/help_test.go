package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRootHelpDescribesFirstSteps(t *testing.T) {
	var output bytes.Buffer
	rootCmd.SetOutput(&output)
	t.Cleanup(func() { rootCmd.SetOutput(nil) })
	if err := rootCmd.Help(); err != nil {
		t.Fatal(err)
	}

	// Check the banner, not just the Available Commands list.
	banner := strings.SplitN(output.String(), "Usage:", 2)[0]
	for _, text := range []string{
		"CTF backend",
		"beast config  Create configuration interactively.",
		"beast init    Initialize dependencies and database schema.",
		"beast run     Start the API server.",
	} {
		if !strings.Contains(banner, text) {
			t.Errorf("root help banner missing %q:\n%s", text, banner)
		}
	}
}
