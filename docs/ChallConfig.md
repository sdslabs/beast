# Challenge configuration

Each challenge has a `beast.toml` at its root. Its directory name must match `challenge.metadata.name`. This example serves `backdoor.png` from the challenge root (`static_dir = ""`).

```toml
[author]
name = "Challenge Author"
email = "author@example.test"
ssh_key = "<author public key>"

[challenge.metadata]
name = "example-static"
type = "static"
flag = "beast{replace_this}"
description = "An example static challenge"
points = 100
assets = ["backdoor.png"]

[challenge.env]
static_dir = ""
```

## Metadata

The author requires `email` and `ssh_key`. Add `[[maintainer]]` entries with the same fields when needed.

Challenge metadata includes `name`, `type`, `flag`, `description`, `difficulty`, `points`, and `tags`. Set `dynamicFlag = true` for a dynamic flag challenge. `maxAttemptLimit` limits failed attempts. Omitting it or setting it to zero leaves attempts unlimited. Use `maxPoints` and `minPoints` to configure the scoring range for dynamic scoring.

Use `preReqs` for prerequisite challenge names, `assets` for downloadable asset paths (relative to `static_dir`, or the challenge root when `static_dir = ""`), and `additionalLinks` for related URLs. Add hints through `[[challenge.metadata.hints]]` entries with `text` and `points`.

Set `instanced = true` for a per-user challenge and `instance_expiration` to override the server's default lifetime in seconds.

## Container deployment

Every non-`static` challenge must provide either a Dockerfile (via `docker_context` or a `Dockerfile` in the challenge root) or a `docker_compose` file.

| Field | Behavior |
| --- | --- |
| `ports` | Container ports for a non-Compose challenge, such as `[8080]`. Beast allocates the host ports from the selected server's `port_range`. The first container port is the primary port for configurations that need one. |
| `docker_context` | Relative path to the challenge Dockerfile (defaults to `Dockerfile` if present in the challenge root). Required unless `docker_compose` is specified. |
| `docker_compose` | Relative path to a Compose file. Publish host ports using environment variables such as `${APP_PORT}:8080`. Beast supplies the host values. |
| `static_dir` | Relative root directory for downloadable challenge assets (defaults to the challenge root when empty). Requested assets must be listed in `challenge.metadata.assets`. |
| `traffic` | Port publishing protocol, such as `tcp` or `udp`. |

Add environment variables through `[[challenge.env.var]]` entries with `key` and `value`. Set container resource overrides in `[resource]` using `cpu_shares`, `memory_limit` in bytes, `pids_limit`, and `cpuslimit`.

## Instanced Compose SSH

An instanced Compose challenge requires a service named `ssh` with exactly one published mapping such as `${SSH_PORT}:22`. Connect that service to the external `hydra-net` and to an internal bridge network. Other services use the internal network and keep their ports within the project. The SSH service needs a project-managed named volume at `/challenge` and a checker script at `/challenge/check.sh`.

Set `docker_compose` and `instanced = true` in `beast.toml`. Beast reads the SSH port variable from the Compose mapping. Provision Hydra on the Docker host as described in [setup](Setup.md#docker-host-and-static-server). Use the first entry in the instance response's `port` array to reach the SSH service.
