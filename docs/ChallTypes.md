# Challenge types

## Static

`type = "static"` publishes only declared `assets`, relative to `static_dir` or the challenge root. Static challenges do not receive a runtime container or port.

## Service, web and bare

These categories use an explicit Dockerfile or Compose project. Define the build, runtime user, and startup command in the image. For example, `_examples/service` uses socat and `_examples/xinetd-service` packages its own xinetd configuration.

## Custom Dockerfile

Beast uses `Dockerfile` at the challenge root by default. Set `docker_context` for a different filename. Dockerfile instructions run as trusted build code.

## Docker Compose

Set `docker_compose` to a Compose file inside the challenge. Beast accepts a constrained service schema, validates resource ceilings and build contexts, allocates port variables, and rejects host-level privilege controls. See [Challenge configuration](ChallConfig.md#compose-environments).

## Instanced challenges

Any supported runtime type may set `instanced = true`. Beast then creates isolated per-user instances with Redis-backed expiry, bounded extension, and administrator cleanup endpoints. Static-only challenges are not meaningful as instanced runtimes.
