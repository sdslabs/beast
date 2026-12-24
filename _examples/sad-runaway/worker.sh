#!/bin/bash
# The legitimate service. It counts the jobs it has done.
count=0
while true; do
    count=$((count + 1))
    echo "$count" > /var/lib/worker/progress.new
    mv /var/lib/worker/progress.new /var/lib/worker/progress
    sleep 2
done
