#!/bin/sh
set -eu

install -d -m 2770 -o 65531 -g 65532 /workspace/data
install -d -m 0700 -o 65531 -g 65532 /workspace/staging

# Environments выпускает сертификат после назначения Docker IP.
while [ ! -f /run/cellestial-tls/ready ]; do
    sleep 1
done
chown 65531:65532 /run/cellestial-tls "$TLS_CA_FILE" "$TLS_CERT_FILE" "$TLS_KEY_FILE"
socket_gid=$(stat -c '%g' /var/run/docker.sock)
exec setpriv --reuid=65531 --regid=65532 --groups="$socket_gid" \
    python -m runtime_agent.rpc.main
