#!/bin/bash
# File checker: reads the player's files through /proc/1/root (needs share_pid).
set -u
root=/proc/1/root
file=$root/var/lib/app/heartbeat

# Absolute symlinks would point into this checker's own files, so reject them.
for path in "$root/var" "$root/var/lib" "$root/var/lib/app" "$file"; do
    [ -L "$path" ] && { echo "symlinks are not allowed"; exit 1; }
done
[ -f "$file" ] || { echo "no heartbeat file"; exit 1; }

# Written by the service itself, not by root...
[ "$(stat -c %u "$file")" = 2001 ] || { echo "heartbeat not written by the app user"; exit 1; }
# ...and recently, so the service is still running.
age=$(( $(date +%s) - $(stat -c %Y "$file") ))
(( age >= 0 && age <= 10 )) || { echo "heartbeat is ${age}s old"; exit 1; }
exit 0
