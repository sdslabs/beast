package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sdslabs/beastv4/core"
)

func TestValidateConfigRetainsExpandedPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	write := func(name string, contents []byte) string {
		t.Helper()
		path := filepath.Join(home, name)
		if err := os.WriteFile(path, contents, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	keyPath := write("ssh-key", []byte("test key"))
	hostsPath := write("known_hosts", nil)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cert := write("cert.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	tlsKey := write("key.pem", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	cfg := BeastConfig{
		PsqlConf:     PsqlConfig{User: "beast", Password: "test", Dbname: "beast", Host: "localhost", Port: "5432"},
		RedisConf:    RedisConfig{Password: "test", Host: "localhost", Port: "6379"},
		JWTSecret:    "01234567890123456789012345678901",
		ServerConfig: ServerConfig{TLSCertFile: cert, TLSKeyFile: tlsKey},
		AvailableServers: map[string]AvailableServer{
			"worker": {Host: " worker.example.com ", Username: "beast", SSHKeyPath: "~/ssh-key", KnownHostsFile: "${HOME}/known_hosts", PortRange: "10000:10010", Active: true},
		},
		GitRemotes: []GitRemote{
			{Url: "git@example.com:challenges.git", RemoteName: "first", Secret: "$HOME/ssh-key", Active: true},
			{Url: "git@example.com:other.git", RemoteName: "second", Secret: "~/ssh-key", Active: true},
		},
	}
	if err := cfg.ValidateConfig(); err != nil {
		t.Fatal(err)
	}
	server := cfg.AvailableServers["worker"]
	if server.Name != "worker" || server.Host != "worker.example.com" || server.SSHKeyPath != keyPath || server.KnownHostsFile != hostsPath {
		t.Fatalf("validated worker mutations lost: %+v", server)
	}
	for _, remote := range cfg.GitRemotes {
		if remote.Secret != keyPath || remote.Branch != core.GIT_REMOTE_DEFAULT_BRANCH {
			t.Fatalf("validated remote mutations lost: %+v", remote)
		}
	}
}

func TestBeastGlobalDirUsesEnvironment(t *testing.T) {
	if want := os.Getenv("BEAST_TEST_EXPECTED_HOME"); want != "" {
		if core.BEAST_GLOBAL_DIR != want {
			t.Fatalf("BEAST_GLOBAL_DIR = %q, want %q", core.BEAST_GLOBAL_DIR, want)
		}
		return
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	for _, custom := range []string{"", filepath.Join(home, "custom")} {
		t.Setenv("BEAST_HOME", custom)
		want := custom
		if want == "" {
			want = filepath.Join(home, ".beast")
		}
		t.Setenv("BEAST_TEST_EXPECTED_HOME", want)
		cmd := exec.Command(os.Args[0], "-test.run=^TestBeastGlobalDirUsesEnvironment$")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("global directory initialization: %v\n%s", err, out)
		}
	}
}

func TestResolveBeastHome(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	for _, custom := range []string{"", filepath.Join(home, "custom"), "relative-data", "~/literal"} {
		t.Run(custom, func(t *testing.T) {
			t.Setenv("BEAST_HOME", custom)
			want := custom
			if custom == "" {
				want = filepath.Join(home, ".beast")
			} else if !filepath.IsAbs(custom) {
				want, err = filepath.Abs(custom)
				if err != nil {
					t.Fatal(err)
				}
			}
			got, err := core.ResolveBeastHome()
			if err != nil || got != want {
				t.Fatalf("ResolveBeastHome() = %q, %v; want %q", got, err, want)
			}
		})
	}
	t.Setenv("HOME", "")
	t.Setenv("BEAST_HOME", "")
	if _, err := core.ResolveBeastHome(); err == nil {
		t.Fatal("missing home must not silently select a relative data directory")
	}
	t.Setenv("BEAST_HOME", home)
	if got, err := core.ResolveBeastHome(); err != nil || got != home {
		t.Fatalf("explicit BEAST_HOME should not require HOME: %q, %v", got, err)
	}
}

func TestResolveBeastHomeFilesystemComponents(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "real", "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		"absolute": filepath.Join(base, "real", "nested"),
		"relative": "real/nested",
		"dangling": "real/missing",
		"self":     "self",
		"loop-a":   "loop-b",
		"loop-b":   "loop-a",
		"growing":  "growing/child",
	} {
		if err := os.Symlink(target, filepath.Join(base, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "file"), nil, 0600); err != nil {
		t.Fatal(err)
	}

	// Execute only the actual teardown resolver, never its signalling/deletion code.
	script, err := os.ReadFile("../../scripts/teardown.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, resolver, found := strings.Cut(string(script), "canonical_path() {")
	if !found {
		t.Fatal("teardown canonical_path function not found")
	}
	resolver, _, found = strings.Cut(resolver, "\n}\n")
	if !found {
		t.Fatal("teardown canonical_path function end not found")
	}
	resolver = "canonical_path() {" + resolver + "\n}\ncanonical_path \"$1\""
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relativeBase, err := filepath.Rel(cwd, base)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, path, want string
		fallback         bool
		wantError        string
	}{
		{name: "absolute symlink before parent", path: base + "/absolute/../data", want: base + "/real/data"},
		{name: "relative input before parent", path: relativeBase + "/absolute/../data", want: base + "/real/data"},
		{name: "relative symlink before parent", path: base + "/relative/../data", want: base + "/real/data"},
		{name: "nonexistent suffix", path: base + "/relative/new/deep", want: base + "/real/nested/new/deep"},
		{name: "nonexistent suffix before parent", path: base + "/relative/new/../data", want: base + "/real/nested/data"},
		{name: "dangling symlink", path: base + "/dangling/child", want: base + "/real/missing/child"},
		{name: "home fallback", path: base + "/absolute/..", fallback: true, want: base + "/real/.beast"},
		{name: "self loop", path: base + "/self", wantError: "too many symbolic links"},
		{name: "mutual loop before parent", path: base + "/loop-a/../data", wantError: "too many symbolic links"},
		{name: "expanding loop", path: base + "/growing", wantError: "too many symbolic links"},
		{name: "file before parent", path: base + "/file/../data", wantError: "not a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shellPath := tc.path
			if tc.fallback {
				t.Setenv("HOME", tc.path)
				t.Setenv("BEAST_HOME", "")
				shellPath += "/.beast"
			} else {
				t.Setenv("BEAST_HOME", tc.path)
			}
			got, err := core.ResolveBeastHome()
			out, shellErr := exec.Command("bash", "-c", resolver, "canonical_path", shellPath).CombinedOutput()
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || shellErr == nil {
					t.Fatalf("Go = %q, %v; shell = %q, %v; want %q error from Go and shell failure", got, err, out, shellErr, tc.wantError)
				}
				return
			}
			if err != nil || got != tc.want || shellErr != nil || string(out) != got+"\n" {
				t.Fatalf("Go = %q, %v; shell = %q, %v; want %q", got, err, out, shellErr, tc.want)
			}
		})
	}
}
