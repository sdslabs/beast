#!/bin/sh
set -eu
umask 077

# ACL SAVE owns this file after initial provisioning. Never reset it on restart.
if [ ! -e /data/users.acl ]; then
    case "$REDIS_USER" in ''|default|*[!A-Za-z0-9_.-]*) echo "Invalid Redis service user" >&2; exit 1;; esac
    case "$REDIS_DB" in ''|*[!0-9]*) echo "Invalid Redis database" >&2; exit 1;; esac
    admin=$(printf %s "${REDIS_DEFAULT_PASSWORD:?}" | sha256sum)
    app=$(printf %s "${REDIS_PASSWORD:?}" | sha256sum)
    cat > /data/users.acl.tmp <<EOF
user default on #${admin%% *} ~* &* +@all
user $REDIS_USER on #${app%% *} ~beast:* &__keyevent@${REDIS_DB}__:expired +ping +select +client|setinfo +get +set +del +exists +expire +incr +pexpire +ttl +scan +sadd +srem +smembers +sismember +lpush +rpop +llen +lrange +eval +multi +exec +discard +watch +unwatch +psubscribe +punsubscribe +config|get +config|set +flushdb +psync +replconf
EOF
    chown redis:redis /data/users.acl.tmp
    mv /data/users.acl.tmp /data/users.acl
fi
exec docker-entrypoint.sh redis-server /usr/local/etc/redis/redis.conf
