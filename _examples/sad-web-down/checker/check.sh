#!/bin/bash
# Network-only checker: it shares the player's network but not their processes.
# Use 127.0.0.1, not localhost: the player controls /etc/hosts.
set -u
headers=$(mktemp)
body=$(curl -fsS -m 5 -D "$headers" http://127.0.0.1/) || { echo "nothing is serving port 80"; exit 1; }
grep -qi '^server: nginx' "$headers" || { echo "port 80 is not served by nginx"; exit 1; }
[[ $body == *"Welcome to Acme Corp"* ]] || { echo "the home page is not being served"; exit 1; }
exit 0
