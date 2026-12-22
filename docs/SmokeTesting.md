# Beast: from a running server to challenge smoke tests

## Scope and assumptions

This is a **manual development smoke test**, not a production deployment or a complete regression suite. It deploys four copies of shipped examples on your current Beast instance:

| Copy name | Shipped example | What it tests |
|---|---|---|
| `smoke-static` | `static-chall` | Static deployment, selected downloads, flag submission |
| `smoke-service` | `service` | Shared Docker build, allocated TCP port, runtime cleanup |
| `smoke-compose` | `compose-type` | Managed Compose ports, web/database project |
| `smoke-instance` | `instanced-service` | Per-account spawn, extend, delete, expiry |

These are **ordinary Beast flag challenges**, not Hydra SSH/checker challenges. The sample services are intentionally weak: use a disposable worker and keep their ports restricted to your test network.

Commands below assume **Bash, curl, jq, Python 3, Docker, and the current `beast` executable**, with commands run on the controller host as the same user that runs Beast. For the simplest first pass, use an active **local Docker worker**. If a challenge is scheduled remotely, connect to that worker's reachable address rather than controller localhost.

Do not rerun `beast init`, reset databases, flush Redis, run the destructive integration harness, or use `challenge purge --all` just for these tests.

## 1. Confirm the current process and paths

From your Beast repository checkout:

```bash
export REPO="$PWD"
export STATE="${BEAST_HOME:-$HOME/.beast}"
export API="https://localhost:5005"
export BEAST_CA="$STATE/secrets/tls.crt"
export LAB="$STATE/uploads"

beast version
docker info >/dev/null
docker compose version
curl --fail-with-body --silent --show-error --cacert "$BEAST_CA" "$API/dummy"
```

Adjust `API` and `BEAST_CA` to your actual listener and trusted certificate. If you use a system-trusted public certificate, you can remove the `--cacert` arguments throughout. Do **not** use `-k`: the API certificate's hostname must match the address you connect to. Tailscale datastore exceptions do not turn off API HTTPS verification.

Beast must be running with the current binary. If it is already healthy, leave it running. Otherwise start it in a separate terminal or through your existing service manager:

```bash
beast run --health-probe
```

Do not launch a second controller alongside an existing one. Background instance cleanup is started by the API; the health-probe option enables additional health checks.

Check that your worker's port range has capacity and is reachable from your test client. The examples use up to 512 MiB, 0.25 CPU, CPU shares 512, and PID limit 100; global resource ceilings must allow them. For Compose, these are aggregate project limits. If your defaults are lower, adjust the copied definitions/Compose services to fit rather than globally removing limits.

## 2. Log in as the existing administrator

```bash
beast getauth --host "$API" --ca-file "$BEAST_CA" --username YOUR_ADMIN_USERNAME
read -r -s -p 'Paste the admin token value, without Bearer: ' ADMIN_TOKEN
printf '\n'

api() {
  curl --fail-with-body --silent --show-error \
    --cacert "$BEAST_CA" \
    -H "Authorization: Bearer $ADMIN_TOKEN" "$@"
}

api "$API/api/info/challenges" | jq .
```

Passwords are prompted rather than embedded in commands. Tokens are secrets: do not paste them into logs or share them in bug reports.

Before continuing, confirm these names do not already belong to someone else's work:

```bash
api "$API/api/info/challenges" |
  jq '.[] | select(.name == "smoke-static" or .name == "smoke-service" or .name == "smoke-compose" or .name == "smoke-instance")'
```

**Expected:** no output. If any name already exists, stop and choose different smoke-test names before deploying.

## 3. Copy and personalize the examples

Use the **exact display name and email of an existing admin or author account**. The display name is not necessarily its login username. Obtain them from your existing account/profile, not from the sample values.

The script refuses to overwrite existing copy directories. It changes only the copies, not repository fixtures, and increases the instance lease to five minutes.

```bash
read -r -p 'Existing admin/author display name: ' SMOKE_AUTHOR_NAME
read -r -p 'Existing admin/author email: ' SMOKE_AUTHOR_EMAIL
export SMOKE_AUTHOR_NAME SMOKE_AUTHOR_EMAIL

python3 - <<'PY'
import json
import os
import pathlib
import shutil

repo = pathlib.Path(os.environ['REPO']).resolve()
lab = pathlib.Path(os.environ['LAB']).resolve()
name = os.environ['SMOKE_AUTHOR_NAME']
email = os.environ['SMOKE_AUTHOR_EMAIL']
if not name or not email:
    raise SystemExit('An existing author/admin display name and email are required')
examples = {
    'static-chall': 'smoke-static',
    'service': 'smoke-service',
    'compose-type': 'smoke-compose',
    'instanced-service': 'smoke-instance',
}
for target in examples.values():
    if (lab / target).exists():
        raise SystemExit(f'Refusing to overwrite {lab / target}')
lab.mkdir(parents=True, exist_ok=True)
for source, target in examples.items():
    dst = lab / target
    shutil.copytree(repo / '_examples' / source, dst)
    path = dst / 'beast.toml'
    text = path.read_text()
    start = text.index('[author]')
    end = text.index('[challenge.metadata]', start)
    author = '[author]\nname = ' + json.dumps(name) + '\nemail = ' + json.dumps(email) + '\n\n'
    text = text[:start] + author + text[end:]
    text = text.replace(f'name = "{source}"', f'name = "{target}"', 1)
    if source == 'instanced-service':
        text = text.replace('instance_expiration = 10', 'instance_expiration = 300', 1)
    path.write_text(text)
    print(dst)
PY
```

Keeping copies in Beast's `uploads/<name>` directory also makes their source discoverable for later named redeploys. The directory basename and metadata name must match.

Validate before deploying:

```bash
for name in smoke-static smoke-service smoke-compose smoke-instance; do
  beast verify --local-directory "$LAB/$name" || break
done
```

All four must pass. If not, resolve the first error before deploying. Common causes are resource ceilings, author details, unsupported Compose fields, or a base image not permitted by your configuration.

## 4. Deploy through the running API

Deploy static and service first; after confirming those work, repeat for Compose and instancing.

```bash
for name in smoke-static smoke-service; do
  api -X POST "$API/api/manage/deploy/local/" \
    --data-urlencode "challenge_dir=$LAB/$name" | jq .
done
```

Builds are queued. A successful request means **accepted**, not necessarily deployed. Check status/details and controller logs:

```bash
api "$API/api/info/challenges" |
  jq '.[] | select(.name | startswith("smoke-")) |
      {id,name,deployedStatus,instanced,instanceExpiration}'
api "$API/api/info/challenge/smoke-service" | jq .
```

Wait until both show `deployed`. Then:

```bash
for name in smoke-compose smoke-instance; do
  api -X POST "$API/api/manage/deploy/local/" \
    --data-urlencode "challenge_dir=$LAB/$name" | jq .
done
```

Wait for all four to be `deployed`. Image pulls and package builds can take a few minutes. If a build fails, inspect the error before retrying; do not treat a queued request as a pass.

## 5. Connect to shared runtimes

For the local worker:

```bash
api "$API/api/info/challenge/smoke-service" | jq '{name,ports,deployedLink}'
SERVICE_PORT=$(api "$API/api/info/challenge/smoke-service" | jq -er '.ports[0]')
nc -v 127.0.0.1 "$SERVICE_PORT"
```

**Expected:** the sample service accepts a TCP connection. No exploitation is needed; close with Ctrl-C.

```bash
api "$API/api/info/challenge/smoke-compose" | jq '{name,ports,deployedLink}'
WEB_PORT=$(api "$API/api/info/challenge/smoke-compose" | jq -er '.ports[0]')
curl --max-time 10 --silent --show-error -i "http://127.0.0.1:$WEB_PORT/"
```

**Expected:** an HTTP response from the sample app. Use the **allocated host port**, not container ports 80/10004. Use the actual worker's reachable IP if it is remote. Do not interpret a browser/network timeout as an API failure until worker routing/firewalls are checked.

## 6. Check static downloads

Build the static image on the controller host if it is not already present:

```bash
make requirements
api -X POST "$API/api/manage/static/deploy" | jq .
```

Deploying the static server recreates its container. Do this only on your development instance if it already serves other content.

The stable public-only root should serve this declared asset:

```bash
curl --fail-with-body --max-time 10 \
  "http://127.0.0.1:8034/static/smoke-static/static/index.html"
```

**Expected:** the sample HTML. This checks the local static container directly; public download links additionally depend on your configured `beast_static_url` and HTTPS reverse proxy. Never expose the private staging tree to make links work.

## 7. Spawn, extend and delete a per-account instance

An admin token is sufficient for a first lifecycle check. To prove player permissions/isolation and scoring, repeat using actual contestant accounts in the next section.

```bash
api -X POST "$API/api/instances/smoke-instance/spawn" | jq .
api "$API/api/instances/smoke-instance" | jq .
```

**Expected:** `instance_id`, one-element `port` array, `default_port`, `created_at`, `expires_at`, and a TTL near 300 seconds. No shared player runtime should have existed before spawn.

```bash
INSTANCE_PORT=$(api "$API/api/instances/smoke-instance" | jq -er '.default_port')
nc -v 127.0.0.1 "$INSTANCE_PORT"
```

Close the connection, then extend:

```bash
api -X POST "$API/api/instances/smoke-instance/extend" \
  --data-urlencode 'seconds=60' | jq .
```

**Expected:** same instance ID and later expiration, limited by the configured maximum extension.

Negative tests (expect an HTTP error; the curl helper will return nonzero):

```bash
# Duplicate spawn must not create a second runtime.
api -X POST "$API/api/instances/smoke-instance/spawn"

# Malformed extension must return 400, not silently extend.
api -X POST "$API/api/instances/smoke-instance/extend" --data-urlencode 'seconds=oops'
```

Delete and respawn:

```bash
api -X DELETE "$API/api/instances/smoke-instance" | jq .
api "$API/api/instances/smoke-instance"       # Expected 404
api -X POST "$API/api/instances/smoke-instance/spawn" | jq .
```

A new instance ID and successful connection prove recreation. Port reuse is permitted after confirmed teardown; a different port is not required.

## 8. Player isolation and flag scoring

Use one or preferably two **real contestant accounts**. Registration currently requires configured SMTP and a verified registration OTP; there is no unauthenticated registration bypass. If you do not have contestants yet, finish the infrastructure checks first and mark scoring/isolation **not tested** rather than assuming an admin solve proves them.

Obtain tokens via `beast getauth` as in step 2. Store them as `PLAYER_TOKEN` and optionally `OTHER_PLAYER_TOKEN`, without `Bearer`. Define:

```bash
player_api() {
  curl --fail-with-body --silent --show-error --cacert "$BEAST_CA" \
    -H "Authorization: Bearer $PLAYER_TOKEN" "$@"
}
```

For static scoring:

```bash
STATIC_ID=$(player_api "$API/api/info/challenges" |
  jq -er '.[] | select(.name == "smoke-static") | .id')

player_api -X POST "$API/api/submit/challenge" \
  --data-urlencode "chall_id=$STATIC_ID" \
  --data-urlencode 'flag=BACKDOOR{SAMPLE_FLAG}' | jq .
```

**Expected:** success on the first correct submission. Submit it again: no second award. Inspect the player's profile and leaderboard; points must not increase twice. An intentionally wrong flag should not award points. Use another unsolved challenge/player if you want to test wrong-before-correct ordering.

For isolation, spawn `smoke-instance` using `player_api`. Another player should see no instance until they spawn their own; their DELETE must not remove the first player's instance. Once both spawn, IDs and simultaneous allocated ports must differ. The first player's instance must remain reachable after the second deletes theirs.

The public sample flag for `smoke-instance` is `FLAG{1nst4nc3d_ch4ll3ng3_w0rks!}`. These fixtures test flag submission, not a Hydra checker API.

## 9. Redeploy, asset freshness and expiry

**Redeploy configuration/history:** edit only `$LAB/smoke-static/beast.toml`, changing description and flag. Keep purchased hints unchanged unless deliberately testing rejection.

```bash
api -X POST "$API/api/manage/challenge/" \
  --data-urlencode 'name=smoke-static' --data-urlencode 'action=redeploy' | jq .
```

Wait for `deployed`. The challenge ID and existing solve/score remain; description updates. Test the new flag with an **unsolved second contestant**—a previously solved contestant cannot be used to distinguish old/new flag validation. The old flag must not solve it.

**Assets:** edit `$LAB/smoke-static/static/index.html`, redeploy again, and fetch the direct static URL. It must show the new content without recreating the static container. Also change `assets` to remove a test file and verify it stops being served after restaging.

**Instance expiry:** inspect the latest instance's `expires_at`. Stop extending and allow expiration plus at least one cleanup cycle. The player's GET should return 404, their runtime should disappear, and a new spawn should succeed. A temporary expired runtime before a cleanup cycle completes is not itself proof of a leak; persistent failures should appear in controller logs.

**Redeploy with an instance:** redeploy `smoke-instance`; old player runtimes must be removed, but existing solves remain. The player must spawn a new instance to get ports again.

Do not leave two controllers sharing these records while testing; the current lifecycle locking is process-local.

## 10. Clean up only the smoke challenges

These purge operations delete smoke challenge records and related scoring/history. Verify the names before running. Management actions are asynchronous: wait for each operation to finish.

```bash
for name in smoke-instance smoke-compose smoke-service smoke-static; do
  api -X POST "$API/api/manage/challenge/" \
    --data-urlencode "name=$name" --data-urlencode 'action=purge' | jq .
  # Wait/check status and logs before continuing if an operation is still active.
done
```

After completion, check:

```bash
api "$API/api/info/challenges" |
  jq '.[] | select(.name | startswith("smoke-"))'
api "$API/api/admin/instances" | jq .
docker ps -a --filter label=beast.challenge=smoke-service
curl --silent --show-error -o /dev/null -w '%{http_code}\n' \
  "http://127.0.0.1:8034/static/smoke-static/static/index.html"
```

**Expected:** no smoke entries/runtimes; the old static URL is 404. Explicitly tagged images may remain by design. Keep the source copies for reproducing failures; purge does not necessarily delete uploaded source directories.

Do not stop the static server if other development challenges still use it. Do not use broad `docker system prune`, database reset, Redis flush, or host teardown to clean up these four challenges.

## What to send if something fails

Send the phase, challenge name, request method/path, HTTP status/body, sanitized controller error, and whether the worker is local or remote. If relevant include `docker ps`, project/container status and bounded runtime logs. Redact passwords, JWTs, reset grants, private keys and database DSNs. A server starting successfully does not by itself certify live migrations, scoring concurrency, restart recovery, or remote-worker failures.
