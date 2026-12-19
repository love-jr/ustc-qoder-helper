#!/bin/sh
set -eu

# A new bind mount can hide the image's pre-owned /data directory.
if [ "$(id -u)" = 0 ]; then
    if [ "$(stat -c '%u:%g:%a' /data)" != "1000:1000:700" ]; then
        chown 1000:1000 /data
        chmod 0700 /data
    fi
    exec setpriv --reuid=1000 --regid=1000 --clear-groups "$@"
fi

exec "$@"
