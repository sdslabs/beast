# Setup

## Host assumptions

Beast is supported on Linux and requires Go 1.23+, Docker Engine, Git, Make, PostgreSQL, and Redis. Install them from trusted packages. `scripts/installenv.sh` verifies Go, Git, Make, and a usable Docker daemon; it deliberately does not install packages or alter system services.

Docker control is root-equivalent. Use a dedicated Beast account and host/VM, keep the management API private, and do not share that account with untrusted users.

## Build

```bash
git clone https://github.com/sdslabs/beastv4.git
cd beastv4
./scripts/installenv.sh
make build
beast version
```

Set `BEAST_OUTPUT=/absolute/path/beast` when a location other than `$(go env GOPATH)/bin/beast` is desired.

## PostgreSQL and Redis

Create or select PostgreSQL and Redis services before initialization. Beast can provision its application database/user and Redis ACL user, but it needs administrator credentials during `beast init`.

For loopback-only development, PostgreSQL may use `sslmode = "disable"` and Redis may use `tls = false`. For any non-loopback address:

- PostgreSQL must use `sslmode = "verify-full"` and `sslrootcert` must identify a readable CA bundle, unless the explicit externally secured transport exception below is enabled.
- Redis must use `tls = true` unless its separate explicit externally secured transport exception below is enabled; configure `ca_file` when the service CA is not in system roots and `server_name` when it differs from the host.

Beast stores only its own keys under `beast:*` and creates a command-scoped Redis ACL. Do not reuse the configured application credentials as datastore administrator credentials.

### Externally secured PostgreSQL transport

`[psql_config].externally_secured_transport` defaults to `false`. Set it to `true` only if you secure the entire connection route with Tailscale or an SSH tunnel and authenticate the intended endpoint. Beast does not detect trusted private/Tailscale addresses or establish the tunnel. For non-loopback connections using a mode other than `verify-full`, this opt-in emits a warning that the PostgreSQL peer certificate is not fully verified. It does not relax SSL-mode or root certificate/file validation, change the requested SSL mode, or affect Redis.

For example, merge these settings into `[psql_config]`, replacing `host` with your database's actual Tailscale name or IP:

```toml
[psql_config]
host = "postgres.your-tailnet.ts.net"
port = "5432"
sslmode = "disable"
externally_secured_transport = true
```

`sslmode = "disable"` is acceptable here **only when traffic is routed through the secured tunnel**. Restrict PostgreSQL exposure and tailnet ACLs/firewalls to authorized peers; prevent unencrypted fallback paths. When Beast runs in a container, verify that container-to-Tailscale endpoint traffic actually traverses the encrypted route: a Docker service name, bridge address, or host gateway alone does not provide encryption. Protect any route segments outside the tunnel as well. Prefer `verify-full` with a trusted CA whenever possible. Explicit `verify-ca` and `verify-full` still require a valid `sslrootcert` file; other modes must not specify it.

### Externally secured Redis transport

`[redis_config].externally_secured_transport` defaults to `false` and is independent of the PostgreSQL flag. Set it to `true` with `tls = false` only when you ensure the entire route is encrypted and the intended Redis peer is authenticated externally, for example through Tailscale or an SSH tunnel. Beast does not establish or verify the secured route and does not automatically trust private or Tailscale addresses. For non-loopback connections this opt-in warns that Redis application-level TLS is off; loopback behavior is unchanged.

For example, merge these settings into `[redis_config]`, replacing `host` with your Redis service's actual Tailscale name or IP:

```toml
[redis_config]
host = "redis.your-tailnet.ts.net"
port = "6379"
tls = false
ca_file = ""
server_name = ""
externally_secured_transport = true
```

This sample does **not** prove traffic takes an encrypted route. Verify the full route, including container-to-endpoint segments, restrict service exposure and tailnet ACLs/firewalls, and prevent unencrypted fallback paths. A Docker service name, bridge address, or host gateway alone does not provide encryption. Prefer Redis TLS whenever possible. The exception does not turn off or downgrade `tls = true`, CA-file validation, or server-name validation. With `tls = false`, both `ca_file` and `server_name` must remain empty, even with the opt-in.

## Initialize

The recommended interactive path is:

```bash
beast init
```

Initialization:

1. Creates `$HOME/.beast` and private subdirectories with mode `0700`.
2. Creates a mode-`0600` configuration and prompts for datastore, worker, resource, and competition settings.
3. Generates a localhost-only development certificate when the default TLS files are both absent.
4. Checks Docker, provisions the Redis ACL and PostgreSQL database, runs schema migrations, and optionally creates an administrator.

For a pre-generated configuration:

```bash
./setup.sh
$EDITOR "$HOME/.beast/config.toml"
beast init
```

`setup.sh` creates unique JWT/PostgreSQL/Redis secrets and builds Beast. It does not install, start, or reconfigure external services. It never overwrites an existing configuration.

For production, replace the generated localhost certificate with a certificate issued for the deployed hostname. The certificate may be public; the key must be a non-symlink regular file with mode `0600`.

## Important configuration controls

Use `_examples/example.config.toml` as the annotated reference.

- `config.toml` must be a non-symlink regular file with mode `0600`.
- `jwt_secret` must be unique and at least 32 bytes.
- `allowed_origins` is an explicit CORS allowlist. Use HTTPS except for loopback development.
- Default CPU, memory, PID, and CPU-count values are also maximum per-challenge overrides.
- Every active worker needs a non-overlapping host `port_range` on that worker.
- Remote workers require a mode-`0600` SSH key and a trusted `known_hosts` file. Beast never accepts an unknown host key automatically.
- Active Git remotes accept SSH URLs only and require a mode-`0600` key.
- Active webhooks must be official HTTPS Slack or Discord webhook URLs.

Remote SSH users need access to Docker on their worker. That permission is root-equivalent; use a dedicated account and key. Beast runs argument-quoted commands and stores remote staging data under the SSH user's `~/.beast` directory.

## Hydra network

Only [checker challenges](ChallConfig.md#checker-challenges) need this. Their players get SSH and often `sudo`, so their instances run on a separate Docker network, `hydra-net`, which stops them from reaching each other, the host, or the internet. Run this on every Docker host that runs checker instances, as root or as a user with `sudo`:

```bash
./scripts/provision/hydra-net-setup.sh
```

The script creates the network and adds `iptables` rules to the `mangle` table, where they come before the rules of Docker and other firewalls. Before every spawn, Beast checks the network and reads the rules, and refuses to spawn a checker challenge if either is missing or changed. Run the script again after a reboot if your rules aren't saved.

Reading the rules needs root. If Beast, or the SSH user on a worker, isn't root, allow this one command with `sudo visudo -f /etc/sudoers.d/beast-hydra`. Replace `beast` with that user, and check the path with `command -v iptables`:

```
beast ALL=(root) NOPASSWD: /usr/sbin/iptables -w -t mangle -S
```

Test it as that user. The output must include `-A PREROUTING -i hydra0 -j BEAST-hydra0` as the first `PREROUTING` rule:

```bash
sudo -n iptables -w -t mangle -S
```

`scripts/provision/hydra-net-teardown.sh --remove-network` removes the network, then the rules. It stops without changing anything while instances are attached.

For events where players get `sudo`, consider turning on Docker's `userns-remap` on that host, so root inside an instance isn't root on the host.

## Run

```bash
beast run --health-probe
```

The default listener is `https://0.0.0.0:5005`. Restrict it with host firewall/security-group rules or a trusted reverse proxy. API documentation is available at `https://<host>:5005/api/docs/index.html`.

Optional run controls include `--auto-deploy`, `--periodic-sync`, `--no-cache`, `--port`, and `--default-author-password-file`. The password file must be a non-symlink regular file with mode `0600` and contain 12–128 bytes.

## Static assets

Build the pinned unprivileged Nginx image with:

```bash
make requirements
```

Deploy it through the authenticated management API. Beast mounts only each challenge's normalized static directory read-only and publishes the container on host port `8034`. Put a TLS reverse proxy in front of that port and configure `beast_static_url` to the public HTTPS origin. No htpasswd file is used.

## Stop and remove local state

```bash
./scripts/teardown.sh
./scripts/teardown.sh --purge-data
```

Teardown obtains or verifies the controller lock before signaling a same-user Beast process. Normal shutdown preserves deployed challenges. `--purge-data` removes local `$BEAST_HOME` (default `$HOME/.beast`) only; PostgreSQL and Redis data are not removed.

Back up the PostgreSQL database and Redis state before destructive reset/restore commands. Those CLI commands require `--yes`.
