# Sample challenges

The maintained examples live in `_examples/`:

- `static-chall`: shared static service.
- `service` and `xinetd-service`: Dockerfiles using socat and xinetd.
- `web-php` and `web-php-mysql`: standalone PHP and a PHP/MySQL Compose project.
- `bare-docker`: custom Dockerfile challenge.
- `compose-type`: constrained multi-service Compose challenge.
- `instanced-service` and `instanced-compose`: per-user runtime instances.
- `sad-web-down`: SSH in and fix a misconfigured nginx. The checker tests it over the network.
- `sad-perms`: give a service its data folder back. The checker reads files through `share_pid`.
- `sad-runaway`: stop a miner and the script that restarts it. The checker reads processes through `share_pid`.
- `sad-symlink`: restore a settings file from a backup. The checker rejects symlinks.
- `sad-compose-redis`: point an app at its Redis. The checker reaches both Compose services.

The `sad-*` examples are [checker challenges](ChallConfig.md#checker-challenges). They need the [Hydra network](Setup.md#hydra-network), and players need an SSH key on their account. Their flags are placeholders: players solve them by passing the check.

Validate an example before deployment:

```bash
beast verify --local-directory "$PWD/_examples/service"
```

Deploying examples executes their setup scripts or Docker build instructions. Review them as code and use a disposable development worker. Example flags and passwords are intentionally public and must never be reused in a competition.

Compose examples use `${VARIABLE}:container-port` mappings. Beast supplies host ports from the selected worker's configured range; hard-coded host ports and arbitrary interpolation are not supported.
