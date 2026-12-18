#!/bin/bash
# Restarts the miner whenever it is killed.
while true; do
    pgrep -f kworkerd >/dev/null || /opt/.cache/kworkerd &
    sleep 3
done
