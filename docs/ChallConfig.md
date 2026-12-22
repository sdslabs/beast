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

Non-static challenges require a Dockerfile or a Compose definition. The Dockerfile defaults to `Dockerfile` in the challenge root. Install dependencies and specify the runtime user and command in the image. Beast drops all capabilities and enables no-new-privileges.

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
