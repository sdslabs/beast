#!/usr/bin/env bash
set -euo pipefail

# Deploy all bundled example challenges, create 7 sample contestant users,
# and submit sample solves for each user against a running Beast server.
#
# Usage:
#   ./_examples/seed_examples.sh
#
# Optional environment overrides:
#   BEAST_URL       (default: http://localhost:5005)
#   BEAST_BIN       (default: beast)
#   BEAST_CONFIG    (default: $HOME/.beast/config.toml)
#   ADMIN_USER      (default: beastadmin)
#   ADMIN_EMAIL     (default: beastadmin@example.test)
#   ADMIN_PASS      (default: BeastAdminPass123!)
#   USER_PASS       (default: BeastUser123!)
#   SSH_PUBKEY      (default: auto-detected from ~/.ssh or generated)
#   DEPLOY_TIMEOUT  (default: 900 seconds)

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BEAST_URL="${BEAST_URL:-http://localhost:5005}"
BEAST_BIN="${BEAST_BIN:-beast}"
BEAST_CONFIG="${BEAST_CONFIG:-$HOME/.beast/config.toml}"
ADMIN_USER="${ADMIN_USER:-beastadmin}"
ADMIN_EMAIL="${ADMIN_EMAIL:-beastadmin@example.test}"
ADMIN_PASS="${ADMIN_PASS:-BeastAdminPass123!}"
USER_PASS="${USER_PASS:-BeastUser123!}"
DEPLOY_TIMEOUT="${DEPLOY_TIMEOUT:-900}"

CHALLENGES=(
  static-chall
  simple
  service
  xinetd-service
  web-php
  web-php-mysql
  bare-docker
  compose-type
  instanced-service
  instanced-compose
)

for cmd in curl python3 "$BEAST_BIN"; do
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "Error: required command not found: $cmd" >&2
    exit 1
  fi
done

if ! curl -fsS "${BEAST_URL}/api/info/competition-info" >/dev/null 2>&1; then
  echo "Error: Beast server is not reachable at ${BEAST_URL}. Start it with: beast run" >&2
  exit 1
fi

TMP_KEY_DIR=""
cleanup() {
  if [ -n "$TMP_KEY_DIR" ] && [ -d "$TMP_KEY_DIR" ]; then
    rm -rf "$TMP_KEY_DIR"
  fi
}
trap cleanup EXIT

resolve_ssh_pubkey() {
  if [ -n "${SSH_PUBKEY:-}" ] && [ -f "${SSH_PUBKEY}" ]; then
    echo "$SSH_PUBKEY"
    return
  fi
  for candidate in \
    "$HOME/.ssh/id_ed25519.pub" \
    "$HOME/.ssh/ed_25519.pub" \
    "$HOME/.ssh/id_rsa.pub"; do
    if [ -f "$candidate" ]; then
      echo "$candidate"
      return
    fi
  done
  TMP_KEY_DIR="$(mktemp -d)"
  ssh-keygen -t ed25519 -N "" -f "$TMP_KEY_DIR/id_ed25519" >/dev/null
  echo "$TMP_KEY_DIR/id_ed25519.pub"
}

PUBKEY_FILE="$(resolve_ssh_pubkey)"
PUBKEY_CONTENT="$(tr -d '\r\n' < "$PUBKEY_FILE")"

echo "[1/6] Authenticating admin user (${ADMIN_USER})..."
login_json() {
  local user="$1"
  local pass="$2"
  curl -sS -w '\n%{http_code}' \
    --data-urlencode "username=${user}" \
    --data-urlencode "password=${pass}" \
    "${BEAST_URL}/auth/login"
}

RESP_WITH_CODE="$(login_json "$ADMIN_USER" "$ADMIN_PASS")"
HTTP_CODE="${RESP_WITH_CODE##*$'\n'}"
RESP_BODY="${RESP_WITH_CODE%$'\n'*}"

if [ "$HTTP_CODE" != "200" ]; then
  echo "Admin login failed (HTTP ${HTTP_CODE}); creating admin via ${BEAST_BIN} create-admin..."
  "$BEAST_BIN" create-admin \
    --name "Beast Admin" \
    --username "$ADMIN_USER" \
    --email "$ADMIN_EMAIL" \
    --password "$ADMIN_PASS" \
    --publickey "$PUBKEY_FILE"
  RESP_WITH_CODE="$(login_json "$ADMIN_USER" "$ADMIN_PASS")"
  HTTP_CODE="${RESP_WITH_CODE##*$'\n'}"
  RESP_BODY="${RESP_WITH_CODE%$'\n'*}"
  if [ "$HTTP_CODE" != "200" ]; then
    echo "Error: failed to log in as admin ${ADMIN_USER}: ${RESP_BODY}" >&2
    exit 1
  fi
fi

ADMIN_TOKEN="$(python3 -c 'import json,sys; print(json.loads(sys.argv[1])["token"])' "$RESP_BODY")"

echo "[2/6] Ensuring competition window is active..."
python3 - "$BEAST_URL" "$ADMIN_TOKEN" <<'PYEOF'
import datetime, json, sys, urllib.parse, urllib.request

base, token = sys.argv[1], sys.argv[2]

def req(method, path, data=None):
    headers = {"Authorization": f"Bearer {token}"}
    body = None
    if data is not None:
        body = urllib.parse.urlencode(data).encode()
        headers["Content-Type"] = "application/x-www-form-urlencoded"
    r = urllib.request.Request(base + path, data=body, headers=headers, method=method)
    with urllib.request.urlopen(r, timeout=30) as resp:
        return json.loads(resp.read().decode())

info = req("GET", "/api/info/competition-info")
now = datetime.datetime.now(datetime.timezone(datetime.timedelta(hours=5, minutes=30)))
start_str = (now - datetime.timedelta(days=1)).strftime("%H:%M:%S UTC: +05:30, %-d %B %Y, %A")
end_str = (now + datetime.timedelta(days=30)).strftime("%H:%M:%S UTC: +05:30, %-d %B %Y, %A")

# Parse ending_time year/month/day roughly or just ensure it's active by checking a dry call?
# Updating ending_time to +30 days when needed keeps submissions open.
def parse_beast_dt(raw):
    parts = raw.split(",")
    if len(parts) < 2:
        return None
    date_part = " ".join(parts[1].strip().split()[:3])
    time_part = parts[0].strip().split()[0]
    return datetime.datetime.strptime(f"{date_part} {time_part}", "%d %B %Y %H:%M:%S").replace(
        tzinfo=datetime.timezone(datetime.timedelta(hours=5, minutes=30))
    )

st = parse_beast_dt(info.get("starting_time", ""))
et = parse_beast_dt(info.get("ending_time", ""))
updates = {}
if st is None or st > now:
    updates["starting_time"] = start_str
if et is None or et <= now:
    updates["ending_time"] = end_str

if updates:
    resp = req("POST", "/api/config/competition-info", updates)
    print("Updated competition window:", resp)
else:
    print("Competition window is already active.")
PYEOF

echo "[3/6] Deploying all ${#CHALLENGES[@]} example challenges..."
python3 - "$BEAST_URL" "$ADMIN_TOKEN" "$SCRIPT_DIR" "$DEPLOY_TIMEOUT" "${CHALLENGES[@]}" <<'PYEOF'
import json, os, sys, time, urllib.error, urllib.parse, urllib.request

base = sys.argv[1]
token = sys.argv[2]
examples_dir = sys.argv[3]
timeout = int(sys.argv[4])
challenges = sys.argv[5:]

in_progress = {"Queued", "Staging", "Commiting", "Committing", "Deploying"}

def req(method, path, data=None):
    headers = {"Authorization": f"Bearer {token}"}
    body = None
    if data is not None:
        body = urllib.parse.urlencode(data).encode()
        headers["Content-Type"] = "application/x-www-form-urlencoded"
    r = urllib.request.Request(base + path, data=body, headers=headers, method=method)
    try:
        with urllib.request.urlopen(r, timeout=30) as resp:
            return resp.status, json.loads(resp.read().decode())
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read().decode())

pending = []
for name in challenges:
    _, st = req("GET", f"/api/status/challenge/{name}")
    status = st.get("status")
    if status == "Deployed":
        print(f"  - {name}: already Deployed")
        continue
    if status in in_progress:
        print(f"  - {name}: already {status}, waiting...")
        pending.append(name)
        continue
    chall_dir = os.path.join(examples_dir, name)
    code, resp = req("POST", "/api/manage/deploy/local/", {"challenge_dir": chall_dir})
    if code != 200:
        raise RuntimeError(f"Failed to queue {name}: HTTP {code} {resp}")
    print(f"  - {name}: queued for deploy")
    pending.append(name)

start = time.time()
last = {}
while pending:
    if time.time() - start > timeout:
        raise RuntimeError(f"Timed out waiting for deployments: {pending}")
    still_pending = []
    for name in pending:
        _, st = req("GET", f"/api/status/challenge/{name}")
        status = st.get("status")
        if last.get(name) != status:
            print(f"  [{time.time()-start:5.1f}s] {name}: {status}", flush=True)
            last[name] = status
        if status == "Deployed":
            continue
        if status == "Undeployed" and time.time() - start > 5:
            raise RuntimeError(f"Deployment failed for {name} (status reverted to Undeployed)")
        still_pending.append(name)
    pending = still_pending
    if pending:
        time.sleep(3)

print("All example challenges are Deployed.")
PYEOF

echo "[4/6] Creating 7 sample contestant users..."
python3 - "$BEAST_URL" "$BEAST_CONFIG" "$USER_PASS" "$PUBKEY_CONTENT" <<'PYEOF'
import json, os, shutil, subprocess, sys, tomllib, urllib.error, urllib.parse, urllib.request

base, cfg_path, user_pass, pubkey = sys.argv[1:5]

USERS = [
    ("Alice", "alice", "alice@example.test"),
    ("Bob", "bob", "bob@example.test"),
    ("Charlie", "charlie", "charlie@example.test"),
    ("Dave", "dave", "dave@example.test"),
    ("Eve", "eve", "eve@example.test"),
    ("Frank", "frank", "frank@example.test"),
    ("Grace", "grace", "grace@example.test"),
]

# If SMTP + auth are configured, pre-mark OTPs verified in PostgreSQL so
# /auth/register succeeds without sending emails to @example.test.
if shutil.which("psql") and os.path.exists(cfg_path):
    with open(cfg_path, "rb") as f:
        cfg = tomllib.load(f)
    mail = cfg.get("mail_config", {})
    if mail.get("smtpHost") and mail.get("smtpPort"):
        psql = cfg.get("psql_config", {})
        pg_host = os.environ.get("POSTGRES_HOST", psql.get("host", "localhost"))
        pg_port = str(os.environ.get("POSTGRES_PORT", psql.get("port", "5432")))
        pg_user = os.environ.get("POSTGRES_USER", psql.get("user", "postgres"))
        pg_db = os.environ.get("POSTGRES_DB", psql.get("dbname", "beast"))
        pg_pass = os.environ.get("POSTGRES_PASSWORD", psql.get("password", ""))

        sql = "\n".join(
            f"INSERT INTO otps (email, code, expiry, verified) "
            f"VALUES ('{email}', '000000', NOW() + interval '1 day', true) "
            f"ON CONFLICT (email) DO UPDATE SET verified = true, expiry = NOW() + interval '1 day';"
            for _, _, email in USERS
        )
        env = os.environ.copy()
        if pg_pass:
            env["PGPASSWORD"] = pg_pass
        subprocess.run(
            ["psql", "-h", pg_host, "-p", pg_port, "-U", pg_user, "-d", pg_db, "-q", "-c", sql],
            env=env,
            check=True,
        )

def req(method, path, data=None):
    headers = {}
    body = None
    if data is not None:
        body = urllib.parse.urlencode(data).encode()
        headers["Content-Type"] = "application/x-www-form-urlencoded"
    r = urllib.request.Request(base + path, data=body, headers=headers, method=method)
    try:
        with urllib.request.urlopen(r, timeout=30) as resp:
            return resp.status, json.loads(resp.read().decode())
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read().decode())

for name, username, email in USERS:
    lcode, _ = req("POST", "/auth/login", {"username": username, "password": user_pass})
    if lcode in (200, 403):
        print(f"  - {username}: already exists")
        continue
    code, resp = req("POST", "/auth/register", {
        "name": name,
        "username": username,
        "email": email,
        "password": user_pass,
        "ssh-key": pubkey,
    })
    if code == 200:
        print(f"  - {username}: created")
    elif code == 406 and "duplicate key" in resp.get("error", ""):
        print(f"  - {username}: already exists")
    else:
        raise RuntimeError(f"Failed to register {username}: HTTP {code} {resp}")
PYEOF

echo "[5/6] Submitting sample solves and incorrect attempts..."
python3 - "$BEAST_URL" "$ADMIN_TOKEN" "$SCRIPT_DIR" "$USER_PASS" <<'PYEOF'
import json, os, sys, tomllib, urllib.error, urllib.parse, urllib.request

base, admin_token, examples_dir, user_pass = sys.argv[1:5]

def req(method, path, data=None, token=None):
    headers = {"Authorization": f"Bearer {token}"} if token else {}
    body = None
    if data is not None:
        body = urllib.parse.urlencode(data).encode()
        headers["Content-Type"] = "application/x-www-form-urlencoded"
    r = urllib.request.Request(base + path, data=body, headers=headers, method=method)
    try:
        with urllib.request.urlopen(r, timeout=30) as resp:
            return resp.status, json.loads(resp.read().decode())
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read().decode())

_, challs = req("GET", "/api/info/challenges", token=admin_token)
id_by_name = {c["name"]: c["id"] for c in challs}

flag_by_name = {}
for cname in id_by_name:
    toml_path = os.path.join(examples_dir, cname, "beast.toml")
    if os.path.exists(toml_path):
        with open(toml_path, "rb") as f:
            data = tomllib.load(f)
        flag_by_name[cname] = data["challenge"]["metadata"]["flag"]

# Note: simple and web-php appear before xinetd-service because xinetd-service declares them as preReqs.
SOLVE_PLAN = {
    "alice":   ["static-chall", "simple", "web-php", "service", "bare-docker", "compose-type", "web-php-mysql", "xinetd-service", "instanced-compose", "instanced-service"],
    "bob":     ["static-chall", "simple", "web-php", "service", "bare-docker", "xinetd-service", "instanced-service"],
    "charlie": ["static-chall", "web-php", "web-php-mysql", "compose-type", "instanced-compose"],
    "dave":    ["simple", "service", "bare-docker", "instanced-service"],
    "eve":     ["static-chall", "simple", "web-php", "compose-type", "xinetd-service"],
    "frank":   ["static-chall", "service", "web-php-mysql", "instanced-compose"],
    "grace":   ["static-chall", "simple", "bare-docker"],
}

# Incorrect attempts submitted before solving (for challenges in SOLVE_PLAN) or on unsolved challenges.
# Each entry maps username -> {challenge_name: [wrong_flag, ...]}.
WRONG_ATTEMPTS = {
    "alice": {
        "web-php": ["BACKDOOR{wrong_php_guess}"],
        "xinetd-service": ["CTF{almost_there}"],
    },
    "bob": {
        "bare-docker": ["FLAG{regex_guess_1}"],
        "compose-type": ["CTF{wrong_compose_flag}"],
        "web-php-mysql": ["CTF{bad_mysql_dump}"],
    },
    "charlie": {
        "web-php-mysql": ["CTF{wrong_sql_flag}"],
        "simple": ["BACKDOOR{nope}"],
        "service": ["CTF{wrong_pwn_attempt}"],
    },
    "dave": {
        "static-chall": ["BACKDOOR{wrong_image_guess}"],
        "web-php": ["BACKDOOR{try_again_php}", "BACKDOOR{still_wrong_php}"],
    },
    "eve": {
        "bare-docker": ["FLAG{bad_regex_1}", "FLAG{bad_regex_2}"],
        "web-php-mysql": ["CTF{sql_error_guess}"],
    },
    "frank": {
        "simple": ["BACKDOOR{wrong_socat}"],
        "bare-docker": ["FLAG{wrong_docker_flag}"],
    },
    "grace": {
        "web-php": ["BACKDOOR{not_this_one}"],
        "service": ["CTF{segfault_guess}"],
        "compose-type": ["CTF{wrong_port_guess}"],
    },
}

def submit_wrong_if_fresh(username, utoken, cname, wrong_flags):
    cid = id_by_name[cname]
    icode, info = req("GET", f"/api/info/challenge/{cname}", token=utoken)
    if icode != 200:
        raise RuntimeError(f"Failed to inspect {cname} for {username}: HTTP {icode} {info}")
    if info.get("solveStatus") or info.get("previousTries", 0) > 0:
        return
    for wflag in wrong_flags:
        scode, sresp = req("POST", "/api/submit/challenge", {"chall_id": str(cid), "flag": wflag}, token=utoken)
        if scode == 200 and sresp.get("success") is False:
            print(f"  - {username} -> {cname}: incorrect attempt ({wflag})")
        else:
            raise RuntimeError(f"Unexpected response for wrong flag {username} on {cname}: HTTP {scode} {sresp}")

for username, chall_names in SOLVE_PLAN.items():
    code, lresp = req("POST", "/auth/login", {"username": username, "password": user_pass})
    if code == 403:
        print(f"  - {username}: skipped (user is banned)")
        continue
    if code != 200:
        raise RuntimeError(f"Login failed for {username}: HTTP {code} {lresp}")
    utoken = lresp["token"]
    user_wrong = WRONG_ATTEMPTS.get(username, {})

    for cname in chall_names:
        if cname in user_wrong:
            submit_wrong_if_fresh(username, utoken, cname, user_wrong[cname])
        cid = id_by_name[cname]
        flag = flag_by_name[cname]
        scode, sresp = req("POST", "/api/submit/challenge", {"chall_id": str(cid), "flag": flag}, token=utoken)
        msg = sresp.get("message", "")
        if scode == 200 and (sresp.get("success") is True or "already been solved" in msg):
            state = "solved" if sresp.get("success") else "already solved"
            print(f"  - {username} -> {cname}: {state}")
        else:
            raise RuntimeError(f"Solve failed for {username} on {cname}: HTTP {scode} {sresp}")

    for cname, wrong_flags in user_wrong.items():
        if cname not in chall_names:
            submit_wrong_if_fresh(username, utoken, cname, wrong_flags)

print("\nLeaderboard summary:")
_, lb = req("GET", "/api/info/leaderboard", token=admin_token)
for entry in lb:
    print(f"  #{entry['rank']} {entry['username']} (id={entry['id']}): {entry['score']} pts")
PYEOF

echo "[6/6] Seeding notification..."
python3 - "$BEAST_URL" "$ADMIN_TOKEN" <<'PYEOF'
import json, sys, urllib.error, urllib.parse, urllib.request

base, admin_token = sys.argv[1], sys.argv[2]
TITLE = "naughty fication"
DESC = "naughty naughty ficatio"

def req(method, path, data=None):
    headers = {"Authorization": f"Bearer {admin_token}"}
    body = None
    if data is not None:
        body = urllib.parse.urlencode(data).encode()
        headers["Content-Type"] = "application/x-www-form-urlencoded"
    r = urllib.request.Request(base + path, data=body, headers=headers, method=method)
    with urllib.request.urlopen(r, timeout=30) as resp:
        return json.loads(resp.read().decode())

existing = req("GET", "/api/notification/available")
if isinstance(existing, list) and any(
    n.get("title") == TITLE and n.get("desc") == DESC for n in existing
):
    print(f"  - Notification '{TITLE}' already exists")
else:
    resp = req("POST", "/api/notification/add", {"title": TITLE, "desc": DESC})
    print(f"  - Added notification '{TITLE}': {resp}")
PYEOF

echo "Done!"
