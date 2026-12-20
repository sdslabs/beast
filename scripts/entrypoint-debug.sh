#!/bin/bash
set -e

# Start forwarder to bridge localhost db connections to host
/usr/local/bin/forwarder &

echo ">>> Building Beast with debug symbols (-gcflags 'all=-N -l')..."
cd /home/tantellam/GolandProjects/beast
go build -gcflags="all=-N -l" -o /tmp/beast-debug ./cmd/beast

echo ">>> Starting Delve headless debugger on :40000..."
echo ">>> Ready for GoLand Remote Debug connection at localhost:40000"
exec dlv exec /tmp/beast-debug --listen=:40000 --headless --api-version=2 --accept-multiclient --continue --only-same-user=false --check-go-version=false -- run -v
