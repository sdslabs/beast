package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
)

func TestPostgresExternallySecuredTransport(t *testing.T) {
	var output bytes.Buffer
	logger := log.StandardLogger()
	originalOutput, originalLevel := logger.Out, logger.GetLevel()
	logger.SetOutput(&output)
	logger.SetLevel(log.WarnLevel)
	t.Cleanup(func() {
		logger.SetOutput(originalOutput)
		logger.SetLevel(originalLevel)
	})

	root := filepath.Join(t.TempDir(), "root.pem")
	if err := os.WriteFile(root, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"db.example.com", "100.101.102.103", "192.168.1.2", "localhost", "127.0.0.1", "::1"} {
		loopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
		for _, optIn := range []bool{false, true} {
			for _, mode := range []string{"", "disable", "allow", "prefer", "require", "verify-ca", "verify-full", "unknown"} {
				t.Run(fmt.Sprintf("%s/opt-in=%t/%s", host, optIn, mode), func(t *testing.T) {
					output.Reset()
					config := PsqlConfig{
						User: "private_user", Password: "private_password", Dbname: "private_database",
						Host: host, Port: "5432", SslMode: mode, ExternallySecuredTransport: optIn,
					}
					if mode == "verify-ca" || mode == "verify-full" {
						config.SSLRootCert = root
					}
					wantError := mode == "unknown" || (!loopback && !optIn && mode != "verify-full")
					err := config.ValidatePsqlConfig()
					if (err != nil) != wantError {
						t.Fatalf("validation error = %v, want error = %t", err, wantError)
					}
					wantWarning := !wantError && !loopback && mode != "verify-full"
					if got := output.String(); wantWarning {
						for _, text := range []string{"level=warning", "PostgreSQL peer certificate is not fully verified", "operator must ensure", "encrypted", "intended peer is authenticated"} {
							if !strings.Contains(got, text) {
								t.Errorf("warning missing %q: %s", text, got)
							}
						}
						for _, secret := range []string{config.User, config.Password, config.Dbname, host, root} {
							if strings.Contains(got, secret) {
								t.Errorf("warning contains config value %q", secret)
							}
						}
					} else if got != "" {
						t.Fatalf("unexpected warning: %s", got)
					}
					wantMode := mode
					if wantMode == "" {
						wantMode = "prefer"
					}
					if config.SslMode != wantMode {
						t.Fatalf("SSL mode changed to %q, want %q", config.SslMode, wantMode)
					}
				})
			}
		}
	}

	for _, mode := range []string{"disable", "allow", "prefer", "require", "verify-ca", "verify-full"} {
		for _, cert := range []string{"", root, filepath.Join(t.TempDir(), "missing.pem"), t.TempDir()} {
			verifiesTLS := mode == "verify-ca" || mode == "verify-full"
			if cert == "" && !verifiesTLS || cert == root && verifiesTLS {
				continue
			}
			t.Run(fmt.Sprintf("invalid-root/%s/%s", mode, cert), func(t *testing.T) {
				output.Reset()
				config := PsqlConfig{
					User: "beast", Password: "secret", Dbname: "beast", Host: "db.example.com", Port: "5432",
					SslMode: mode, SSLRootCert: cert, ExternallySecuredTransport: true,
				}
				if err := config.ValidatePsqlConfig(); err == nil {
					t.Fatal("expected root certificate validation error")
				}
				if strings.Contains(output.String(), "externally_secured_transport") {
					t.Fatalf("invalid config emitted transport exception warning: %s", output.String())
				}
				if config.SslMode != mode {
					t.Fatalf("SSL mode was downgraded to %q", config.SslMode)
				}
			})
		}
	}
}

func TestStrictTOMLPostgresExternallySecuredTransport(t *testing.T) {
	for _, setting := range []string{"", "externally_secured_transport = false\n", "externally_secured_transport = true\n"} {
		t.Run(setting, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte("[psql_config]\n"+setting), 0600); err != nil {
				t.Fatal(err)
			}
			var config BeastConfig
			if err := decodeTOMLFileStrict(path, &config); err != nil {
				t.Fatal(err)
			}
			if got, want := config.PsqlConf.ExternallySecuredTransport, strings.Contains(setting, "true"); got != want {
				t.Fatalf("externally_secured_transport = %t, want %t", got, want)
			}
		})
	}
}
