package main

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/sdslabs/beastv4/core/config"
)

func TestPromptRedisExternalTransport(t *testing.T) {
	for _, host := range []string{"redis.example.com", "redis.tailnet.ts.net", "100.101.102.103", "192.168.1.2", "2001:db8::1"} {
		for _, answer := range []string{"yes", "no", "", "default"} {
			t.Run(host+"/"+answer, func(t *testing.T) {
				configuration := config.RedisConfig{Host: host, Password: "secret", Port: "6379", ExternallySecuredTransport: true}
				want := configuration
				want.ExternallySecuredTransport = answer == "yes"
				calls := 0
				promptRedisExternalTransport(&configuration, func(prompt string, options []string) string {
					calls++
					for _, text := range []string{"WARNING", "Redis application-level TLS is off", "entire route is encrypted", "intended peer is authenticated externally", "default: no"} {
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
					t.Fatalf("calls = %d, configuration = %+v, want %+v", calls, configuration, want)
				}
			})
		}
	}
}

func TestPromptRedisExternalTransportSkips(t *testing.T) {
	for _, host := range []string{"localhost", "127.0.0.1", "127.10.20.30", "::1", "::ffff:127.0.0.1", "redis.example.com"} {
		for _, tls := range []bool{false, true} {
			if host == "redis.example.com" && !tls {
				continue
			}
			t.Run(fmt.Sprintf("%s/tls=%t", host, tls), func(t *testing.T) {
				configuration := config.RedisConfig{Host: host, TLS: tls, CAFile: "root.pem", ServerName: "redis.example.com", ExternallySecuredTransport: true}
				want := configuration
				want.ExternallySecuredTransport = false
				promptRedisExternalTransport(&configuration, func(string, []string) string {
					t.Fatal("unexpected exception prompt")
					return "yes"
				})
				if configuration != want {
					t.Fatalf("configuration = %+v, want %+v", configuration, want)
				}
			})
		}
	}
}
