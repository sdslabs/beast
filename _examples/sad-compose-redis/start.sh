#!/bin/sh
python3 /opt/app/server.py >/tmp/app.log 2>&1 &
exec sleep infinity
