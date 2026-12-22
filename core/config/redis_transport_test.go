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

func TestRedisExternallySecuredTransport(t *testing.T) {
	var output bytes.Buffer
	logger := log.StandardLogger()
	originalOutput, originalLevel := logger.Out, logger.GetLevel()
	logger.SetOutput(&output)
	logger.SetLevel(log.WarnLevel)
	t.Cleanup(func() {
		logger.SetOutput(originalOutput)
		logger.SetLevel(originalLevel)
	})

	for _, host := range []string{"redis.example.com", "redis.tailnet.ts.net", "100.101.102.103", "192.168.1.2", "10.0.0.1", "2001:db8::1", "localhost", "127.0.0.1", "127.10.20.30", "::1", "::ffff:127.0.0.1"} {
		loopback := host == "localhost" || host == "127.0.0.1" || host == "127.10.20.30" || host == "::1" || host == "::ffff:127.0.0.1"
		for _, optIn := range []bool{false, true} {
			for _, tls := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/opt-in=%t/tls=%t", host, optIn, tls), func(t *testing.T) {
					output.Reset()
					configuration := RedisConfig{User: "private_user", Password: "private_password", Host: host, Port: "6379", TLS: tls, ExternallySecuredTransport: optIn}
					want := configuration
					wantError := !loopback && !tls && !optIn
					if err := configuration.ValidateRedisConfig(); (err != nil) != wantError {
						t.Fatalf("validation error = %v, want error = %t", err, wantError)
					}
					if configuration != want {
						t.Fatalf("validation changed configuration: %+v", configuration)
					}
					if got := output.String(); !loopback && !tls && optIn {
						for _, text := range []string{"level=warning", "Redis", "externally_secured_transport", "application-level TLS is off", "operator must ensure", "entire route is encrypted", "intended peer is authenticated externally"} {
							if !strings.Contains(got, text) {
								t.Errorf("warning missing %q: %s", text, got)
							}
						}
						for _, secret := range []string{configuration.User, configuration.Password, host, configuration.Port} {
							if strings.Contains(got, secret) {
								t.Errorf("warning contains configuration value %q", secret)
							}
						}
					} else if got != "" {
						t.Fatalf("unexpected warning: %s", got)
					}
				})
			}
		}
	}

	root := filepath.Join(t.TempDir(), "root.pem")
	if err := os.WriteFile(root, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, optIn := range []bool{false, true} {
		for _, tls := range []bool{false, true} {
			for _, test := range []struct {
				name string
				edit func(*RedisConfig)
			}{
				{"missing-password", func(c *RedisConfig) { c.Password = "" }},
				{"missing-host", func(c *RedisConfig) { c.Host = "" }},
				{"missing-port", func(c *RedisConfig) { c.Port = "" }},
				{"invalid-user", func(c *RedisConfig) { c.User = "invalid user" }},
				{"invalid-host", func(c *RedisConfig) { c.Host = "invalid host" }},
				{"invalid-port", func(c *RedisConfig) { c.Port = "65536" }},
				{"invalid-server-name", func(c *RedisConfig) { c.ServerName = "invalid name" }},
				{"missing-ca", func(c *RedisConfig) { c.CAFile = filepath.Join(t.TempDir(), "missing.pem") }},
				{"directory-ca", func(c *RedisConfig) { c.CAFile = t.TempDir() }},
				{"ca-without-tls", func(c *RedisConfig) { c.TLS = false; c.CAFile = root }},
				{"name-without-tls", func(c *RedisConfig) { c.TLS = false; c.ServerName = "redis.example.com" }},
			} {
				t.Run(fmt.Sprintf("%s/opt-in=%t/tls=%t", test.name, optIn, tls), func(t *testing.T) {
					output.Reset()
					configuration := RedisConfig{Password: "secret", Host: "redis.example.com", Port: "6379", TLS: tls, ExternallySecuredTransport: optIn}
					test.edit(&configuration)
					wantTLS := configuration.TLS
					if err := configuration.ValidateRedisConfig(); err == nil {
						t.Fatal("expected validation error")
					}
					if strings.Contains(output.String(), "externally_secured_transport") {
						t.Fatalf("invalid configuration emitted exception warning: %s", output.String())
					}
					if configuration.TLS != wantTLS {
						t.Fatal("TLS setting changed")
					}
				})
			}
		}
		configuration := RedisConfig{Password: "secret", Host: "redis.example.com", Port: "6379", TLS: true, CAFile: root, ServerName: "redis.example.com", ExternallySecuredTransport: optIn}
		output.Reset()
		want := configuration
		if err := configuration.ValidateRedisConfig(); err != nil {
			t.Fatal(err)
		}
		if configuration != want || output.Len() != 0 {
			t.Fatalf("TLS configuration changed or emitted warning: %+v, %s", configuration, output.String())
		}
	}
}

func TestStrictTOMLRedisExternallySecuredTransport(t *testing.T) {
	for _, setting := range []string{"", "externally_secured_transport = false\n", "externally_secured_transport = true\n", "externally_secured_transport = \"true\"\n", "externally_secured_transpor = true\n"} {
		t.Run(setting, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte("[redis_config]\n"+setting), 0600); err != nil {
				t.Fatal(err)
			}
			var configuration BeastConfig
			wantError := strings.Contains(setting, "\"true\"") || strings.Contains(setting, "transpor =")
			if err := decodeTOMLFileStrict(path, &configuration); (err != nil) != wantError {
				t.Fatalf("decode error = %v, want error = %t", err, wantError)
			}
			if !wantError && configuration.RedisConf.ExternallySecuredTransport != strings.Contains(setting, "true") {
				t.Fatalf("unexpected Redis opt-in: %t", configuration.RedisConf.ExternallySecuredTransport)
			}
			if configuration.PsqlConf.ExternallySecuredTransport {
				t.Fatal("Redis flag enabled PostgreSQL exception")
			}
		})
	}
}
