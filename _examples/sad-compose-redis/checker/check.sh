#!/bin/bash
# Compose checker: joins the internal network and reaches services by name.
#
# It stores a random value in the real cache, then asks the app for it. Only
# an app that is really connected to the cache can return that value.
set -u
password=c4che-p4ss-2026
key="check-$RANDOM$RANDOM"
value="$(head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n')"

exec 3<>/dev/tcp/db/6379 || { echo "cannot reach the cache"; exit 1; }
printf 'AUTH %s\r\nSET %s %s EX 60\r\n' "$password" "$key" "$value" >&3
read -r -t 5 auth <&3 && read -r -t 5 set <&3 || { echo "the cache did not answer"; exit 1; }
[[ $auth == +OK* && $set == +OK* ]] || { echo "could not store the test value"; exit 1; }
exec 3>&-

answer=$(curl -fsS -m 5 "http://ssh:8080/get?key=$key") || { echo "the app could not read from the cache"; exit 1; }
[ "$answer" = "$value" ] || { echo "the app returned the wrong value"; exit 1; }
exit 0
