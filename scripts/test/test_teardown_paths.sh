#!/usr/bin/env bash
set -euo pipefail

repo_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
fixture=$(mktemp -d)
# Deliberately do not invoke real rm, even to clean up this small fixture.
echo "Teardown test fixture (retained): ${fixture}"
mkdir -p "${fixture}/bin" "${fixture}/home/user" "${fixture}/data"
export TEST_LOG="${fixture}/calls"
export HOME="${fixture}/home/user"
export PATH="${fixture}/bin:${PATH}"
printf '123\n' > "${HOME}/controller.lock"
printf '123\n' > "${fixture}/home/controller.lock"
ln -s "${HOME}" "${fixture}/home-link"
ln -s "${fixture}/home" "${fixture}/parent-link"
ln -s / "${fixture}/root-link"
ln -s "${fixture}/data" "${fixture}/data-link"
ln -s loop "${fixture}/loop"
for cmd in rm flock stat; do
  printf '#!/usr/bin/env bash\nprintf "%%s\\n" "%s $*" >> "$TEST_LOG"\nexit 1\n' "${cmd}" > "${fixture}/bin/${cmd}"
  chmod +x "${fixture}/bin/${cmd}"
done
# rm is always fake and successful; process control is stubbed even if a guard regresses.
printf '#!/usr/bin/env bash\nprintf "%%s\\n" "$*" >> "$TEST_LOG"\n' > "${fixture}/bin/rm"
printf 'kill() { printf "kill %%s\\n" "$*" >> "$TEST_LOG"; return 1; }\n' > "${fixture}/bash-env"
export BASH_ENV="${fixture}/bash-env"

reject() {
  : > "${TEST_LOG}"
  if BEAST_HOME="$1" bash "${repo_dir}/scripts/teardown.sh" --purge-data > "${fixture}/output" 2>&1; then
    echo "unsafe path accepted: $1" >&2
    exit 1
  fi
  if [[ -s "${TEST_LOG}" ]]; then
    echo "unsafe path performed work before refusal: $1" >&2
    exit 1
  fi
}
for path in / // /. "${HOME}" "${HOME}/" "${HOME}/." "${HOME}/../user" \
  "${fixture}/home" "${fixture}/home/.." "${fixture}/home-link/" \
  "${fixture}/parent-link" "${fixture}/root-link" "${fixture}/root-link/tmp" \
  "${fixture}/home-link/.." "${fixture}/home/missing/../user" "${fixture}/loop" \
  /usr /var /tmp; do
  reject "${path}"
done

reject "$(cd /var/.. && pwd -P)"
: > "${TEST_LOG}"
if BEAST_HOME="${fixture}/home-link" bash "${repo_dir}/scripts/teardown.sh" > "${fixture}/output" 2>&1; then
  echo "stop-only call accepted unsafe alias" >&2
  exit 1
fi
[[ ! -s "${TEST_LOG}" ]] || { echo "stop-only call signalled unsafe controller" >&2; exit 1; }

for path in "${fixture}/data" "${fixture}/data-link" "${fixture}/data/new/nested"; do
  : > "${TEST_LOG}"
  BEAST_HOME="${path}" bash "${repo_dir}/scripts/teardown.sh" --purge-data > "${fixture}/output"
  canonical_fixture=$(cd -- "${fixture}" && pwd -P)
  expected="-rf -- ${canonical_fixture}/data"
  if [[ "${path}" == */new/nested ]]; then expected+="/new/nested"; fi
  IFS= read -r actual < "${TEST_LOG}"
  [[ "${actual}" == "${expected}" ]] || { echo "unexpected fake rm arguments: ${actual}" >&2; exit 1; }
done
: > "${TEST_LOG}"
BEAST_HOME="${fixture}/data" bash "${repo_dir}/scripts/teardown.sh" > "${fixture}/output"
[[ ! -s "${TEST_LOG}" ]] || { echo "stop-only call removed data" >&2; exit 1; }
: > "${TEST_LOG}"
(cd -- "${fixture}" && BEAST_HOME="data-link" bash "${repo_dir}/scripts/teardown.sh" --purge-data > "${fixture}/output")
IFS= read -r actual < "${TEST_LOG}"
[[ "${actual}" == "-rf -- ${canonical_fixture}/data" ]] || { echo "relative path resolution failed" >&2; exit 1; }
: > "${TEST_LOG}"
BEAST_HOME= bash "${repo_dir}/scripts/teardown.sh" --purge-data > "${fixture}/output"
IFS= read -r actual < "${TEST_LOG}"
[[ "${actual}" == "-rf -- ${canonical_fixture}/home/user/.beast" ]] || { echo "default home resolution failed" >&2; exit 1; }
echo "teardown path regression tests passed (all rm/process operations stubbed)"
