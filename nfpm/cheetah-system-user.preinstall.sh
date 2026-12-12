#!/bin/sh
set -e

# Create cheetah group if it doesn't exist
if ! getent group cheetah > /dev/null 2>&1; then
    groupadd --system cheetah
fi

# Create cheetah user if it doesn't exist
if ! getent passwd cheetah > /dev/null 2>&1; then
    useradd \
        --system \
        --gid cheetah \
        --no-create-home \
        --home-dir /var/lib/cheetah \
        --shell /sbin/nologin \
        cheetah
fi
