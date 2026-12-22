#!/usr/bin/env bash

set -euo pipefail

purge_data=false
case "${1:-}" in
  "") ;;
  --purge-data) purge_data=true ;;
  *) echo "usage: $0 [--purge-data]" >&2; exit 2 ;;
esac

beast_dir=${BEAST_HOME:-"${HOME}/.beast"}

# Resolve aliases, including symlink ancestors of missing paths, without relying
# on GNU-only realpath flags. Process .. AFTER symlinks and bound symlink loops.
canonical_path() {
  local pending=$1 resolved= component target links=0
  [[ "${pending}" == /* ]] || pending="${PWD}/${pending}"
  while [[ -n "${pending}" ]]; do
    component=${pending%%/*}
    if [[ "${pending}" == */* ]]; then
      pending=${pending#*/}
    else
      pending=
    fi
    case "${component}" in
      ''|.) continue ;;
      ..) resolved=${resolved%/*}; continue ;;
    esac
    if [[ -L "${resolved}/${component}" ]]; then
      links=$((links + 1))
      [[ ${links} -le 40 ]] || return 1
      target=$(readlink -- "${resolved}/${component}") || return 1
      if [[ "${target}" == /* ]]; then resolved=; fi
      pending="${target}${pending:+/${pending}}"
    else
      resolved="${resolved}/${component}"
      if [[ -e "${resolved}" && ! -d "${resolved}" && -n "${pending}" ]]; then
        return 1
      fi
    fi
  done
  printf '%s\n' "${resolved:-/}"
}

# Validate BEFORE opening a lock, signalling a process, or removing data.
if [[ -z "${HOME:-}" ]] || ! home_dir=$(canonical_path "${HOME}") ||
   ! beast_dir=$(canonical_path "${beast_dir}"); then
  echo "unable to resolve Beast data path safely" >&2
  exit 1
fi
case "${beast_dir}" in
  /|/bin|/sbin|/etc|/usr|/var|/tmp|/opt|/home|/root|/Users|/System|/Library|/Applications)
    echo "refusing unsafe Beast data path: ${beast_dir}" >&2
    exit 1 ;;
esac
if [[ "${home_dir}" == "${beast_dir}" || "${home_dir}" == "${beast_dir}/"* ]]; then
  echo "refusing Beast data path containing home: ${beast_dir}" >&2
  exit 1
fi
# Compare canonical system paths too (for example /var -> /private/var).
for system_dir in /bin /sbin /etc /usr /var /tmp /opt /home /root /Users /System /Library /Applications; do
  if ! canonical_system_dir=$(canonical_path "${system_dir}"); then
    echo "unable to resolve system path safely: ${system_dir}" >&2
    exit 1
  fi
  if [[ "${beast_dir}" == "${canonical_system_dir}" || "${canonical_system_dir}" == "${beast_dir}/"* ]]; then
    echo "refusing unsafe Beast data path: ${beast_dir}" >&2
    exit 1
  fi
done
lock_file="${beast_dir}/controller.lock"

if [[ -f "${lock_file}" ]]; then
  if ! command -v flock >/dev/null 2>&1; then
    echo "flock is required to verify the Beast controller lock" >&2
    exit 1
  fi
  exec 9<>"${lock_file}"
  if flock --nonblock 9; then
    flock --unlock 9
  else
    read -r controller_pid <&9 || true
    if [[ ! "${controller_pid:-}" =~ ^[0-9]+$ ]] || ! kill -0 "${controller_pid}" 2>/dev/null; then
      echo "controller lock is held but its PID is invalid; data was not removed" >&2
      exit 1
    fi
    executable=$(readlink -f "/proc/${controller_pid}/exe" 2>/dev/null || true)
    if [[ $(basename -- "${executable}") != beast ]]; then
      echo "refusing to signal PID ${controller_pid}: it is not a Beast process" >&2
      exit 1
    fi
    if [[ $(stat -c '%u' "/proc/${controller_pid}" 2>/dev/null || true) != "$(id -u)" ]]; then
      echo "refusing to signal PID ${controller_pid}: it belongs to another user" >&2
      exit 1
    fi
    kill -TERM "${controller_pid}"
    for _ in {1..60}; do
      if ! kill -0 "${controller_pid}" 2>/dev/null; then
        break
      fi
      sleep 1
    done
    if kill -0 "${controller_pid}" 2>/dev/null; then
      echo "Beast did not stop within 60 seconds; data was not removed" >&2
      exit 1
    fi
  fi
fi

if [[ "${purge_data}" == true ]]; then
  rm -rf -- "${beast_dir}"
  echo "Removed Beast local data at ${beast_dir}. External PostgreSQL and Redis data were not removed."
else
  echo "Beast is stopped. Use --purge-data to remove ${beast_dir}."
fi
