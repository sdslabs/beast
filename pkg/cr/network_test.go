package cr

import (
	"errors"
	"strings"
	"testing"
)

func TestVerifyHydraNetwork(t *testing.T) {
	network := func(driver, bridge, icc string) string {
		return `{"Driver":"` + driver + `","Options":{"com.docker.network.bridge.name":"` + bridge + `","com.docker.network.bridge.enable_icc":"` + icc + `"}}`
	}
	for _, test := range []struct {
		name, output string
		err          error
		want         string
	}{
		{"valid", network("bridge", "hydra0", "false"), nil, ""},
		{"missing", "No such network", errors.New("exit 1"), "hydra-net-setup.sh"},
		{"driver", network("overlay", "hydra0", "false"), nil, "bridge driver"},
		{"bridge", network("bridge", "br0", "false"), nil, "bridge interface"},
		{"icc", network("bridge", "hydra0", "true"), nil, "enable_icc=false"},
		{"icc unset", `{"Driver":"bridge","Options":{"com.docker.network.bridge.name":"hydra0"}}`, nil, "enable_icc=false"},
		{"ipv6", strings.Replace(network("bridge", "hydra0", "false"), "{", `{"EnableIPv6":true,`, 1), nil, "IPv6"},
		{"garbage", "warning", nil, "inspect Docker network"},
	} {
		err := VerifyHydraNetworkWith(func(...string) (string, error) { return test.output, test.err }, func() (string, error) { return hydraRules, nil }, "hydra-net", "hydra0")
		if (test.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), test.want)) {
			t.Errorf("%s: error = %v, want %q", test.name, err, test.want)
		}
	}
}

const hydraRules = `-P PREROUTING ACCEPT
-N BEAST-hydra0
-A PREROUTING -i hydra0 -j BEAST-hydra0
-A PREROUTING -j OTHER
-A BEAST-hydra0 -m conntrack --ctstate RELATED,ESTABLISHED -j RETURN
-A BEAST-hydra0 -j DROP
`

func TestVerifyHydraNetworkRequiresFirewall(t *testing.T) {
	docker := func(...string) (string, error) {
		return `{"Driver":"bridge","Options":{"com.docker.network.bridge.name":"hydra0","com.docker.network.bridge.enable_icc":"false"}}`, nil
	}
	for _, test := range []struct {
		name, rules string
		err         error
		want        string
	}{
		{"valid", hydraRules, nil, ""},
		{"unreadable", "sudo: a password is required", errors.New("exit 1"), "passwordless sudo"},
		{"lost", "-P PREROUTING ACCEPT\n", nil, "not firewalled"},
		{"shadowed jump", strings.Replace(hydraRules, "-A PREROUTING", "-A PREROUTING -j ACCEPT\n-A PREROUTING", 1), nil, "not the first"},
		{"no drop", strings.Replace(hydraRules, "-A BEAST-hydra0 -j DROP\n", "", 1), nil, "unexpected rules"},
		{"extra accept", strings.Replace(hydraRules, "-A BEAST-hydra0", "-A BEAST-hydra0 -j ACCEPT\n-A BEAST-hydra0", 1), nil, "unexpected rules"},
	} {
		err := VerifyHydraNetworkWith(docker, func() (string, error) { return test.rules, test.err }, "hydra-net", "hydra0")
		if (test.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), test.want)) {
			t.Errorf("%s: error = %v, want %q", test.name, err, test.want)
		}
	}
}

func TestGetSingleInternalNetwork(t *testing.T) {
	for _, test := range []struct{ networks, want string }{
		{`{"hydra-net":{},"internal-a":{}}`, "internal-a"},
		{`{"hydra-net":{},"internal-a":{},"open":{}}`, "internal-a"},
		{`{"hydra-net":{}}`, ""},
		{`{"internal-a":{},"internal-b":{}}`, ""},
	} {
		docker := func(arguments ...string) (string, error) {
			if arguments[0] == "container" {
				return test.networks, nil
			}
			name := arguments[len(arguments)-1]
			if name == "hydra-net" {
				t.Error("hydra network must be skipped")
			}
			if strings.HasPrefix(name, "internal") {
				return "true\n", nil
			}
			return "false\n", nil
		}
		got, err := GetSingleInternalNetworkWith(docker, "id", "hydra-net")
		if got != test.want || (err == nil) != (test.want != "") {
			t.Errorf("%s: got %q, %v", test.networks, got, err)
		}
	}
}
