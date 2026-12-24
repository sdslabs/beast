package utils

import (
	"path/filepath"
	"strings"
	"testing"
)

const validCheckerCompose = `services:
  ssh:
    cap_drop: [ALL]
    cap_add: [CHOWN, DAC_OVERRIDE, FOWNER, FSETID, SETUID, SETGID, KILL, NET_BIND_SERVICE, SYS_CHROOT, AUDIT_WRITE]
    mem_limit: 128m
    cpus: 0.1
    pids_limit: 50
    ports: ["${SSH_PORT}:22"]
    networks: [exposed, internal]
  db:
    cap_drop: [ALL]
    mem_limit: 128m
    cpus: 0.1
    pids_limit: 50
    networks: [internal]
networks:
  exposed:
    external: true
    name: hydra-net
  internal:
    internal: true
`

func TestExtractPortsFromCheckerCompose(t *testing.T) {
	path := writeCompose(t, validCheckerCompose)
	ports, err := ExtractPortsFromCheckerCompose(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(ports) != 1 || ports[0] != "SSH_PORT" {
		t.Fatalf("unexpected ports: %v", ports)
	}
	if _, err := ExtractPortsFromCompose(path); err == nil {
		t.Fatal("ordinary challenges must not get the checker rules")
	}
}

func TestExtractPortsFromCheckerComposeRejections(t *testing.T) {
	const (
		sshDrop  = "  ssh:\n    cap_drop: [ALL]\n"
		dbDrop   = "  db:\n    cap_drop: [ALL]\n"
		sshNets  = "networks: [exposed, internal]"
		dbNets   = "networks: [internal]"
		sshPorts = `ports: ["${SSH_PORT}:22"]`
		intNet   = "  internal:\n    internal: true\n"
	)
	tests := []struct{ name, old, new, want string }{
		{"no ssh service", "  ssh:\n", "  box:\n", `must define the service "ssh"`},
		{"privileged", sshDrop, sshDrop + "    privileged: true\n", "cannot be privileged"},
		{"host pid", sshDrop, sshDrop + "    pid: host\n", "host namespace"},
		{"device", sshDrop, sshDrop + "    devices: [/dev/kvm:/dev/kvm]\n", "additional host privileges"},
		{"docker socket", sshDrop, sshDrop + "    volumes: [/var/run/docker.sock:/var/run/docker.sock]\n", "host volume source"},
		{"unconfined", sshDrop, sshDrop + "    security_opt: [seccomp:unconfined]\n", "forbidden security_opt"},
		{"restart", sshDrop, sshDrop + "    restart: always\n", "restart policy"},
		{"interpolation", sshDrop, sshDrop + "    environment: [\"A=${HOME}\"]\n", "interpolation"},
		{"unknown field", sshDrop, sshDrop + "    use_api_socket: true\n", "use_api_socket"},
		{"network mode", dbDrop, dbDrop + "    network_mode: bridge\n", "network_mode"},
		{"host network", dbDrop, dbDrop + "    network_mode: host\n", "forbidden network_mode"},
		{"capability", dbDrop, dbDrop + "    cap_add: [SYS_ADMIN]\n", "forbidden capability"},
		{"net raw", dbDrop, dbDrop + "    cap_add: [NET_RAW]\n", "forbidden capability"},
		{"keeps capabilities", dbDrop, "  db:\n", "cap_drop to ALL"},
		{"wrong port", ":22\"]", ":2222\"]", "must publish"},
		{"udp", ":22\"]", ":22/udp\"]", "must publish"},
		{"fixed port", "${SSH_PORT}:22", "2222:22", "must publish"},
		{"no port", sshPorts, "ports: []", "exactly one port"},
		{"two ports", sshPorts, `ports: ["${SSH_PORT}:22", "${WEB_PORT}:80"]`, "exactly one port"},
		{"db publishes", dbNets, dbNets + "\n    ports: [\"${DB_PORT}:3306\"]", "cannot publish ports"},
		{"db on hydra", dbNets, sshNets, "cannot join the network"},
		{"db on default network", "    " + dbNets + "\n", "", "must join the internal network"},
		{"ssh off hydra", sshNets, dbNets, `must join the network "hydra-net"`},
		{"ssh off internal", sshNets, "networks: [exposed]", "must join the internal network"},
		{"network options", dbNets, "networks: {internal: {aliases: [ssh]}}", "cannot unmarshal"},
		{"other external network", "name: hydra-net", "name: host", "is not allowed"},
		{"missing hydra", "  exposed:\n    external: true\n    name: hydra-net\n", "", "must define the external network"},
		{"network reaches outside", intNet, "  internal: {}\n", "internal: true"},
		{"shared internal network", intNet, intNet + "    name: shared\n", "cannot set a name"},
		{"host driver", intNet, intNet + "    driver: macvlan\n", "forbidden driver"},
		{"second internal network", intNet, intNet + "  other:\n    internal: true\n", "exactly one internal network"},
		{"external volume", intNet, intNet + "volumes:\n  data:\n    external: true\n", "external volume"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if !strings.Contains(validCheckerCompose, test.old) {
				t.Fatalf("fixture does not contain %q", test.old)
			}
			path := writeCompose(t, strings.Replace(validCheckerCompose, test.old, test.new, 1))
			_, err := ExtractPortsFromCheckerCompose(path, true)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected %q error, got %v", test.want, err)
			}
		})
	}
}

func TestCheckerComposeWithoutSudoRequiresNoNewPrivileges(t *testing.T) {
	const option = "    security_opt: [no-new-privileges:true]\n"
	sshOnly := strings.Replace(validCheckerCompose, "  ssh:\n", "  ssh:\n"+option, 1)
	for name, content := range map[string]string{"neither service": validCheckerCompose, "ssh only": sshOnly} {
		if _, err := ExtractPortsFromCheckerCompose(writeCompose(t, content), false); err == nil || !strings.Contains(err.Error(), "must enable no-new-privileges") {
			t.Fatalf("%s: expected a no-new-privileges error, got %v", name, err)
		}
	}
	both := strings.Replace(sshOnly, "  db:\n", "  db:\n"+option, 1)
	if _, err := ExtractPortsFromCheckerCompose(writeCompose(t, both), false); err != nil {
		t.Fatal(err)
	}
}

func TestValidateCheckerComposeResources(t *testing.T) {
	path := writeCompose(t, validCheckerCompose)
	if err := ValidateCheckerComposeResources(path, 256<<20, 100, 0.2); err != nil {
		t.Fatal(err)
	}
	if err := ValidateCheckerComposeResources(path, 128<<20, 100, 0.2); err == nil {
		t.Fatal("expected the combined memory limit to be enforced")
	}
	path = writeCompose(t, strings.Replace(validCheckerCompose, "    pids_limit: 50\n", "", 1))
	if err := ValidateCheckerComposeResources(path, 256<<20, 100, 0.2); err == nil {
		t.Fatal("expected a missing pids_limit to be rejected")
	}
}

func TestCheckerExampleComposePassesSecurityValidation(t *testing.T) {
	path := filepath.Join("..", "_examples", "sad-compose-redis", "docker-compose.yml")
	if _, err := ExtractPortsFromCheckerCompose(path, true); err != nil {
		t.Fatal(err)
	}
}
