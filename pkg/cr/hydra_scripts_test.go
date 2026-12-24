package cr

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runHydraScript runs a provisioning script with fake host commands and
// returns the state-changing commands it issued, in order.
func runHydraScript(t *testing.T, script string, environment []string, arguments ...string) (string, error) {
	t.Helper()
	bin := t.TempDir()
	logFile := filepath.Join(bin, "log")
	for name, body := range map[string]string{
		"sudo": `exec "$@"`,
		"docker": `case "$1 $2" in
"network ls") [ -z "$FAKE_DOCKER_DOWN" ] || exit 1; [ -z "$FAKE_NETWORK" ] || echo hydra-net ;;
"network inspect") case "$*" in *Driver*) echo bridge ;; *bridge.name*) echo hydra0 ;; *) echo false ;; esac ;;
*) echo "docker $*" >> "$FAKE_LOG"; [ -z "$FAKE_DOCKER_FAIL" ] || exit 1 ;;
esac`,
		"iptables": `case "$*" in
*"-S PREROUTING") printf '%s\n' '-P PREROUTING ACCEPT' '-A PREROUTING -j OTHER' '-A PREROUTING -i hydra0 -j BEAST-hydra0' ;;
*"-S "*) ;;
*" -C "*) exit 1 ;;
*) echo "iptables $*" >> "$FAKE_LOG" ;;
esac`,
		"iptables-restore": `[ -z "$FAKE_IPTABLES_FAIL" ] || exit 1; sed 's/^/restore /' >> "$FAKE_LOG"`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command("bash", append([]string{filepath.Join("..", "..", "scripts", "provision", script)}, arguments...)...)
	command.Env = append(append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "FAKE_LOG="+logFile), environment...)
	output, err := command.CombinedOutput()
	t.Logf("%s", output)
	log, _ := os.ReadFile(logFile)
	return string(log), err
}

func TestHydraSetup(t *testing.T) {
	log, err := runHydraScript(t, "hydra-net-setup.sh", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A rerun must move a misplaced jump to the top, in one transaction.
	want := `restore *mangle
restore :BEAST-hydra0 - [0:0]
restore -A BEAST-hydra0 -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN
restore -A BEAST-hydra0 -j DROP
restore -D PREROUTING -i hydra0 -j BEAST-hydra0
restore -I PREROUTING 1 -i hydra0 -j BEAST-hydra0
restore COMMIT
docker network create `
	if !strings.HasPrefix(log, want) {
		t.Fatalf("commands:\n%s\nwant:\n%s", log, want)
	}

	log, err = runHydraScript(t, "hydra-net-setup.sh", []string{"FAKE_IPTABLES_FAIL=1"})
	if err == nil || log != "" {
		t.Fatalf("a failed firewall setup left state behind: %v\n%s", err, log)
	}
}

func TestHydraTeardownKeepsRulesWhileNetworkExists(t *testing.T) {
	for _, test := range []struct {
		name         string
		environment  []string
		arguments    []string
		rulesRemoved bool
	}{
		{"removed", []string{"FAKE_NETWORK=1"}, []string{"--remove-network"}, true},
		{"already gone", nil, nil, true},
		{"network rm fails", []string{"FAKE_NETWORK=1", "FAKE_DOCKER_FAIL=1"}, []string{"--remove-network"}, false},
		{"network kept", []string{"FAKE_NETWORK=1"}, nil, false},
		{"docker down", []string{"FAKE_DOCKER_DOWN=1"}, []string{"--remove-network"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			log, err := runHydraScript(t, "hydra-net-teardown.sh", test.environment, test.arguments...)
			if removed := strings.Contains(log, "iptables "); removed != test.rulesRemoved || (err == nil) != test.rulesRemoved {
				t.Fatalf("rules removed = %v, error = %v, commands:\n%s", removed, err, log)
			}
		})
	}
}
