#!/bin/bash
# Process checker: lists the player's processes (needs share_pid).
#
# Only bash builtins are used below. With share_pid, root can kill the
# checker's commands; killing a builtin means killing this whole script,
# which fails the check instead of skipping a step.
set -u
found_worker=0
for dir in /proc/[0-9]*; do
    mapfile -d '' args < "$dir/cmdline" 2>/dev/null || continue
    command="${args[*]:-}"
    case $command in
        *kworkerd* | *update-agent*) echo "the miner or its restarter is still running"; exit 1 ;;
        */usr/local/bin/worker*) found_worker=1 ;;
    esac
done
(( found_worker )) || { echo "the worker service is not running"; exit 1; }
exit 0
