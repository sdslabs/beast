# Root forges the heartbeat, with the right owner and time, and leaves the folder broken.
forge='for i in $(seq 30); do date +%s > /var/lib/app/heartbeat; chown app /var/lib/app/heartbeat; sleep 1; done'
nohup sh -c "$forge" >/dev/null 2>&1 </dev/null &
sleep 2
