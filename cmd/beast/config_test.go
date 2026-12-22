package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/sdslabs/beastv4/core/config"
)

func TestPromptPostgresExternalTransport(t *testing.T) {
	for _, host := range []string{"db.example.com", "100.101.102.103", "192.168.1.2", "2001:db8::1"} {
		for _, mode := range []string{"disable", "allow", "prefer", "require", "verify-ca"} {
			for _, answer := range []string{"yes", "no", "", "default"} {
				t.Run(host+"/"+mode+"/"+answer, func(t *testing.T) {
					configuration := config.PsqlConfig{
						Host: host, SslMode: mode, SSLRootCert: "root.pem", ExternallySecuredTransport: true,
					}
					want := configuration
					want.ExternallySecuredTransport = answer == "yes"
					calls := 0
					promptPostgresExternalTransport(&configuration, func(prompt string, options []string) string {
						calls++
						for _, text := range []string{"WARNING", "peer certificate is not fully verified", "entire route is encrypted", "intended peer is authenticated", "default: no"} {
							if !strings.Contains(prompt, text) {
								t.Errorf("prompt missing %q: %s", text, prompt)
							}
						}
						if !reflect.DeepEqual(options, []string{"no", "yes"}) {
							t.Fatalf("options = %v, want no first", options)
						}
						if answer == "default" {
							return options[0]
						}
						return answer
					})
					if calls != 1 || configuration != want {
						t.Fatalf("calls = %d, config = %+v, want %+v", calls, configuration, want)
					}
				})
			}
		}
	}
}

func TestPromptPostgresExternalTransportSkips(t *testing.T) {
	for _, host := range []string{"localhost", "127.0.0.1", "127.10.20.30", "::1", "::ffff:127.0.0.1", "db.example.com"} {
		for _, mode := range []string{"disable", "verify-ca", "verify-full"} {
			if host == "db.example.com" && mode != "verify-full" {
				continue
			}
			t.Run(host+"/"+mode, func(t *testing.T) {
				configuration := config.PsqlConfig{
					Host: host, SslMode: mode, SSLRootCert: "root.pem", ExternallySecuredTransport: true,
				}
				want := configuration
				want.ExternallySecuredTransport = false
				promptPostgresExternalTransport(&configuration, func(string, []string) string {
					t.Fatal("unexpected exception prompt")
					return "yes"
				})
				if configuration != want {
					t.Fatalf("config = %+v, want %+v", configuration, want)
				}
			})
		}
	}
}

func TestGenerateConfigSecret(t *testing.T) {
	first, err := generateConfigSecret(32)
	if err != nil {
		t.Fatal(err)
	}
	second, err := generateConfigSecret(32)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) < 32 || first == second {
		t.Fatalf("generated secrets are not sufficiently distinct: %q %q", first, second)
	}
}
