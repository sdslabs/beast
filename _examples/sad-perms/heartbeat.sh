#!/bin/sh
while true; do
    date +%s > /var/lib/app/heartbeat 2>>/tmp/heartbeat.err
    sleep 2
done
