# Challenge configuration

Every challenge directory contains a strict TOML file named `beast.toml`. Unknown keys are rejected. Generate a parseable static scaffold with `beast new`, then validate changes with:

```bash
beast verify --local-directory /absolute/path/to/challenge
```

Challenge names must match `^[a-z0-9][a-z0-9._-]{0,63}$`. Referenced files/directories must be relative, regular entries that resolve inside the challenge root; symlinks and path traversal are rejected during validation/staging.

## Author and maintainers

```toml
[author]
name = "Author Name"
email = "author@example.com"

[[maintainer]]
name = "Maintainer Name"
email = "maintainer@example.com"
```

Email is required and must be canonical. Existing users identified by email become challenge managers; ownership is enforced by management, logs, and execution endpoints.

## Metadata

```toml
[challenge.metadata]
name = "example-web"
type = "web:php"
flag = "flag{replace-me}"
dynamicFlag = false
difficulty = "medium"
description = "Example challenge"
tags = ["web", "php"]
points = 500
minPoints = 100
maxPoints = 500
maxAttemptLimit = 0
preReqs = []
assets = ["download.zip"]
additionalLinks = ["https://example.invalid/rules"]
instanced = false
instance_expiration = 300

[[challenge.metadata.hints]]
text = "A bounded hint"
points = 50
```

`flag` may be empty only when `dynamicFlag = true`. `maxAttemptLimit = 0` means unlimited attempts. Point ranges must be internally consistent. Prerequisites must be valid challenge names, links must be HTTP(S), and each asset must exist beneath `static_dir` (default challenge root).

Instanced challenges create per-user runtime instances. Expiration falls back to the global instance default when omitted; extensions and per-user counts are capped globally.

## Dockerfile environments

Non-static challenges require a Dockerfile or a Compose definition. The Dockerfile defaults to `Dockerfile` in the challenge root. Install dependencies and specify the runtime user and command in the image. Beast drops all capabilities and enables no-new-privileges. Only [checker challenges](#checker-challenges) relax this.

```toml
[challenge.env]
ports = [8080]
default_port = 8080
docker_context = "Dockerfile"
traffic = "tcp"

[[challenge.env.var]]
key = "FLAG_FILE"
value = "secrets/flag"
```

Rules:

- One to three unique container ports in `1..65535` are allowed; `default_port` must be one of them.
- Instance responses contain all allocated host ports in the `port` array, ordered by the configured container ports or, for Compose, alphabetically by variable name. The response's `default_port` is the host port corresponding to the configured default.
- `traffic` is `tcp` or `udp`.
- Environment `value` names a file inside the challenge. Beast passes the container path (for example `/challenge/secrets/flag`) as the variable value. The Dockerfile must copy that file into the image.
- `docker_context` names a Dockerfile inside the challenge. Custom Dockerfiles are trusted build code.

Static challenges need no runtime. Only files named in `assets` are published. Set `static_dir` to use a separate asset directory excluded from the image build context.

## Compose environments

```toml
[challenge.env]
docker_compose = "docker-compose.yml"
default_port_var = "APP_PORT"
static_dir = "public"
```

Use a distinct host variable per binding, for example `${APP_PORT}:8080` or `${DNS_PORT}:53/udp`. Only port interpolation is accepted. Each service must drop all capabilities and enable `no-new-privileges:true`. Only `CHOWN`, `DAC_OVERRIDE`, `FOWNER`, `SETGID`, and `SETUID` may be added back. Build contexts and Dockerfiles must remain inside the challenge directory, and every service must comply with global resource ceilings.

`docker_compose` and `docker_context` are mutually exclusive.

## Checker challenges

A checker challenge gives each player a broken machine over SSH, often with `sudo`, and Beast checks whether they fixed it. The check runs in a separate container built from the challenge's `checker/` directory, so a player with root can't read or change it.

```
my-challenge/
  beast.toml
  Dockerfile            # the player's machine
  checker/
    Dockerfile          # the checker image; must place check.sh at /check/check.sh and make it executable
    check.sh            # exit 0 = solved, anything else = not solved
```

```toml
[challenge.metadata]
instanced = true

[challenge.env]
ports = [22]
default_port = 22

[challenge.checker]
timeout = 30        # seconds, 1-120, default 30
sudo = false        # true: players can use sudo, if the image sets it up
share_pid = false   # true: the checker sees the player's processes, and their files at /proc/1/root/
```

Adding `[challenge.checker]`, even empty, turns the challenge into a checker challenge:

- `instanced = true` is required, and the challenge can't be named `checker`.
- Dockerfile challenges must expose port 22 over TCP. `default_port` is the SSH port, so it must be 22; that is also its default here.
- The image must provide `sshd` and a user named `beast` in the group `beast-grp`. Beast adds the player's public key to that user.
- Players can't submit a flag. Only a passing check solves the challenge, even if `flag` is set.
- Players give their public key in the optional `ssh-key` field at registration. A checker challenge can't be spawned without one.
- `checker/` is kept out of the player's image, and its files can't be listed in `assets`.
- The Docker host needs the [Hydra network](Setup.md#hydra-network).

### Extra privileges

Ordinary challenges drop every capability and can't use `sudo`. A checker challenge's instances keep these capabilities instead, which `sshd` needs:

`CHOWN DAC_OVERRIDE FOWNER FSETID SETUID SETGID KILL NET_BIND_SERVICE SYS_CHROOT AUDIT_WRITE`

`sudo` stays blocked by `no-new-privileges`, even if the image installs it. To give players `sudo`, set `sudo = true` under `[challenge.checker]`, install it in the challenge's `Dockerfile` and add a sudoers file, for example `beast ALL=(ALL) NOPASSWD:ALL` in `/etc/sudoers.d/beast` with mode 440. See `_examples/sad-perms`.

### Compose checker challenges

The rules in [Compose environments](#compose-environments) still apply, including `cap_drop: [ALL]` and resource limits on every service, with these differences:

- `cap_add` may use any capability listed above, and with `sudo = true`, `no-new-privileges:true` is optional. Keep it on services that players don't log in to.
- The service named `ssh` is the player's machine. It publishes exactly one port, `${VARIABLE}:22`, and no other service publishes any.
- Declare two networks: the external `hydra-net`, and one with `internal: true`. Every service lists the internal network under `networks`; only `ssh` also joins `hydra-net`.

See `_examples/sad-compose-redis`.

### Writing check.sh

What the checker can reach:

| Challenge | Reach |
|---|---|
| Dockerfile | The player's ports on `127.0.0.1` |
| Compose | Every service on the internal network, by service name (the player's box is `ssh`) |
| Either, with `share_pid = true` | The player's processes and files under `/proc/1/root/` |

With `share_pid = true`, the checker always runs as root, even if its image sets another `USER`. That lets it read the player's files and keeps the player out of its own, so don't switch to another user in `check.sh`.

Rules for `check.sh`. The player is root, so assume they can fake anything on their machine:

- Check the state the fix changes, not only the symptom. For example: the folder's owner, not just a fresh file.
- Never run the player's binaries (`/proc/1/root/usr/bin/...`). Use the checker image's own tools.
- Exit 0 only on positive proof. Any error must end in a non-zero exit.
- Reject symlinks under `/proc/1/root/`: absolute links resolve inside the checker's own filesystem.
- Use `127.0.0.1`, not `localhost`, and `curl -m 5` or similar timeouts.
- Don't put the expected answer in arguments or output.
- For process checks with `share_pid`, use bash builtins over `/proc/*/cmdline`. The player can rename processes, so check what the process does as well.

Players only see that their instance doesn't solve the challenge yet. The exit code and output go to Beast's log, so use different exit codes for different steps to help organizers debug. Exit code 124 means the check timed out. A check that fails because the instance expired or was deleted meanwhile doesn't count as an attempt.

## Resources

```toml
[resource]
cpu_shares = 256
cpuslimit = 0.20
memory_limit = 268435456
pids_limit = 64
```

Omitted or zero values inherit global defaults. A challenge may request less, never more, than the configured global ceilings.

## Archives and uploads

Uploaded ZIP/TAR content is bounded by entry count and expanded size. Absolute paths, `..`, duplicate paths, symlinks, devices, FIFOs, sockets, and overwrite attempts are rejected. Staging copies regular files only and never follows links.
