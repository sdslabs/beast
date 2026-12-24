# The miner is gone, but the worker only exists as a frozen process.
pkill -f /tmp/idle
pkill -STOP -f /usr/local/bin/worker
nohup sh -c 'sleep 30; pkill -CONT -f /usr/local/bin/[w]orker' >/dev/null 2>&1 </dev/null &
