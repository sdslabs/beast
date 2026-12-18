#!/bin/sh
/usr/local/bin/worker &
/usr/local/bin/update-agent &
exec sleep infinity
