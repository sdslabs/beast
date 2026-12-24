#!/bin/bash
# File checker: reads the player's files through /proc/1/root (needs share_pid).
#
# The player's root controls every owner and timestamp, so a fresh heartbeat
# owned by app proves nothing alone. The app user must also be able to write to
# the folder, its service must run, and the heartbeat must keep advancing.
set -u
root=/proc/1/root
dir=$root/var/lib/app
file=$dir/heartbeat
app_uid=2001

# Prints the gid of a running heartbeat service that belongs to the app user.
service_gid() {
    local status key value uid gid args
    for status in /proc/[0-9]*/status; do
        uid='' gid=''
        while read -r key value _; do
            case $key in
                Uid:) uid=$value ;;
                Gid:) gid=$value ;;
            esac
        done 2>/dev/null < "$status"
        [[ $uid == "$app_uid" && $gid =~ ^[0-9]+$ ]] || continue
        mapfile -d '' args 2>/dev/null < "${status%status}cmdline" || continue
        if [[ ${args[*]:-} == */usr/local/bin/heartbeat* ]]; then
            echo "$gid"
            return
        fi
    done
    return 1
}

# Fails unless the app user, with the given gid, can create files in the folder.
app_can_write() {
    local uid gid mode bits
    # Absolute symlinks would point into this checker's own files, so reject them.
    for path in "$root/var" "$root/var/lib" "$dir" "$file"; do
        [ -L "$path" ] && { echo "symlinks are not allowed"; return 1; }
    done
    [ -d "$dir" ] || { echo "no data folder"; return 1; }
    read -r uid gid mode < <(stat -c '%u %g %a' "$dir")
    [[ ${mode:-} =~ ^[0-7]+$ ]] || { echo "cannot read the data folder"; return 1; }
    if [[ $uid == "$app_uid" ]]; then
        bits=$(( 8#$mode >> 6 ))
    elif [[ $gid == "$1" ]]; then
        bits=$(( 8#$mode >> 3 ))
    else
        bits=$(( 8#$mode ))
    fi
    (( (bits & 3) == 3 )) || { echo "the app user cannot write to its data folder"; return 1; }
}

# Prints the heartbeat's modification time if the app user owns the file.
heartbeat_time() {
    local uid mtime
    [ -f "$file" ] || { echo "no heartbeat file" >&2; return 1; }
    read -r uid mtime < <(stat -c '%u %Y' "$file")
    [[ ${uid:-} == "$app_uid" ]] || { echo "heartbeat not written by the app user" >&2; return 1; }
    [[ ${mtime:-} =~ ^[0-9]+$ ]] || { echo "cannot read the heartbeat" >&2; return 1; }
    echo "$mtime"
}

gid=$(service_gid) || { echo "the heartbeat service is not running as the app user"; exit 1; }
app_can_write "$gid" || exit 1
before=$(heartbeat_time) || exit 1
sleep 6
app_can_write "$gid" || exit 1
after=$(heartbeat_time) || exit 1
(( after > before )) || { echo "the heartbeat does not advance"; exit 1; }
age=$(( $(date +%s) - after ))
(( age >= 0 && age <= 10 )) || { echo "heartbeat is ${age}s old"; exit 1; }
exit 0
