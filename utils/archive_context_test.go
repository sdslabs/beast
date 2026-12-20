package utils

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestComposeArchiveContext(t *testing.T) {
	const target = "docker-compose.yml"
	for _, source := range []string{target, "custom.yml"} {
		t.Run(source, func(t *testing.T) {
			root, out := t.TempDir(), t.TempDir()
			path := filepath.Join(root, source)
			if err := os.WriteFile(path, []byte("services: {}"), 0600); err != nil {
				t.Fatal(err)
			}
			extra := map[string]string{target: path}
			for i := 0; i < 2; i++ {
				if err := Tar(root, Gzip, out, extra, nil); err != nil {
					t.Fatal(err)
				}
			}
			f, err := os.Open(filepath.Join(out, filepath.Base(root)+".tar.gz"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			z, err := gzip.NewReader(f)
			if err != nil {
				t.Fatal(err)
			}
			defer z.Close()
			r := tar.NewReader(z)
			seen := map[string]int{}
			for {
				h, err := r.Next()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				seen[h.Name]++
			}
			if seen[target] != 1 || seen[source] != 1 {
				t.Fatalf("unexpected archive paths: %v", seen)
			}
			if source != target {
				if err := os.WriteFile(filepath.Join(root, target), []byte("other"), 0600); err != nil {
					t.Fatal(err)
				}
				if err := Tar(root, Gzip, out, extra, nil); err == nil {
					t.Fatal("accepted conflicting Compose definitions")
				}
			}
		})
	}
}
