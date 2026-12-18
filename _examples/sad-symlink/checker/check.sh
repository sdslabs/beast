#!/bin/bash
# Symlink checker: tests the "reject symlinks" rule. A player who links the
# settings file to a file inside this checker must not pass.
set -u
root=/proc/1/root
settings=$root/etc/app/settings.conf
backup=$root/var/backups/app/settings.conf

for path in "$root/etc" "$root/etc/app" "$settings" "$root/var" "$root/var/backups" "$root/var/backups/app" "$backup"; do
    [ -L "$path" ] && { echo "symlinks are not allowed: ${path#$root}"; exit 1; }
done
[ -f "$settings" ] || { echo "settings file is missing"; exit 1; }

expected='mode=production
workers=4
log_level=warn'
[ "$(< "$settings")" = "$expected" ] || { echo "settings do not match the backup"; exit 1; }
exit 0
