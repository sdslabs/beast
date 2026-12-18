#!/bin/sh
setpriv --reuid=app --regid=app --init-groups /usr/local/bin/heartbeat &
exec sleep infinity
