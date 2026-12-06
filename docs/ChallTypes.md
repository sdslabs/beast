# Challenge types

Set `type` in `[challenge.metadata]` and the deployment settings in `[challenge.env]`.

| Type | Deployment settings |
| --- | --- |
| `static` | Place public assets in the challenge directory or set `static_dir`. Beast stages the files and serves them through the asset API or a separate static server. |
| `service` | Provide a `Dockerfile` (via `docker_context`, or `Dockerfile` in the challenge root) and container `ports`, or provide `docker_compose`. Typically used for TCP services such as `xinetd` or `socat` binaries. |
| `bare` | Provide a `Dockerfile` (via `docker_context`, or `Dockerfile` in the challenge root) and container `ports`, or provide `docker_compose`. |
| `web` | Provide a `Dockerfile` (via `docker_context`, or `Dockerfile` in the challenge root) and container `ports`, or provide `docker_compose`. |

For all non-`static` challenge types, the author must provide either a Dockerfile (`docker_context`, defaulting to `Dockerfile` if present) or a `docker_compose` file under `[challenge.env]`.

Set `instanced = true` in the metadata to prepare a containerized challenge for per-user spawning. Instanced Compose has a separate SSH and networking contract. See the [configuration reference](ChallConfig.md).
