#!/bin/bash
# Process checker: watches the player's processes for a few seconds (needs share_pid).
#
# The player can rename processes, so names alone prove nothing. No process may
# keep burning CPU, and the worker must make progress. This grades behavior: a
# player who writes their own working replacement for the worker passes, and so
# does one who only slows the miner to below max_ticks.
#
# Only bash builtins are used for the checks. With share_pid, root can kill the
# checker's commands; killing a builtin means killing this whole script, which
# fails the check instead of skipping a step. Killing sleep only repeats it.
set -u
window=8        # seconds; longer than the restarter's 3 second loop
max_ticks=40    # 1/100 CPU seconds, about 5% of a CPU over the window
progress=/proc/1/root/var/lib/worker/progress

read_progress() {
    local path
    for path in /proc/1/root/var /proc/1/root/var/lib /proc/1/root/var/lib/worker "$progress"; do
        [ -L "$path" ] && { echo "symlinks are not allowed"; exit 1; }
    done
    count=''
    [ -f "$progress" ] && read -r count 2>/dev/null < "$progress"
    # Checked before any arithmetic: bash would run code hidden in the value.
    [[ $count =~ ^[1-9][0-9]{0,14}$ ]] || { echo "the worker service has no progress"; exit 1; }
}

check_names() {
    local dir args command found_worker=0
    for dir in /proc/[0-9]*; do
        mapfile -d '' args 2>/dev/null < "$dir/cmdline" || continue
        command="${args[*]:-}"
        case $command in
            *kworkerd* | *update-agent*) echo "the miner or its restarter is still running"; exit 1 ;;
            */usr/local/bin/worker*) found_worker=1 ;;
        esac
    done
    (( found_worker )) || { echo "the worker service is not running"; exit 1; }
}

# Sets ticks[pid:starttime] to the CPU time of each process and its reaped children.
declare -A ticks
read_ticks() {
    local dir line fields
    ticks=()
    for dir in /proc/[0-9]*; do
        [[ ${dir#/proc/} == "$$" ]] && continue
        line=''
        IFS= read -rd '' line 2>/dev/null < "$dir/stat"
        # The name is in parentheses and can contain anything; numbers follow it.
        read -ra fields <<< "${line##*) }"
        (( ${#fields[@]} > 19 )) || continue
        ticks[${dir#/proc/}:${fields[19]}]=$(( fields[11] + fields[12] + fields[13] + fields[14] ))
    done
}

check_names
read_progress
first_count=$count
read_ticks
declare -A before
for key in "${!ticks[@]}"; do before[$key]=${ticks[$key]}; done

end=$(( SECONDS + window ))
while (( SECONDS < end )); do sleep 1; done

read_ticks
used=0
for key in "${!ticks[@]}"; do
    delta=$(( ticks[$key] - ${before[$key]:-0} ))
    (( delta > 0 )) && used=$(( used + delta ))
done
(( used <= max_ticks )) || { echo "something still burns CPU: $used ticks in ${window}s"; exit 1; }

check_names
read_progress
(( count > first_count )) || { echo "the worker service makes no progress"; exit 1; }
exit 0
