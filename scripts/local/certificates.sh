#!/bin/sh
# Выпускает CA и сертификаты и ключи JWT для локального стенда в отдельном каталоге каждого сервиса.
set -eu
umask 077

root=/output
# Добавляет ключи и в уже подготовленный каталог сертификатов.
ensure_access_keys() {
    identity="$root/tls/identity"
    workspace="$root/tls/workspace"
    if [ -s "$identity/access.key" ] && [ -s "$identity/access.pub" ] && [ -s "$workspace/access.pub" ]; then
        return 0
    fi
    if [ ! -s "$identity/access.key" ]; then
        openssl genpkey -algorithm Ed25519 -out "$stage/access.key"
        chown 10001:10001 "$stage/access.key"
        rm -f "$identity/access.pub" "$workspace/access.pub"
        mv "$stage/access.key" "$identity/access.key"
    fi
    openssl pkey -in "$identity/access.key" -pubout -out "$stage/access.pub"
    chown 10001:10001 "$stage/access.pub"
    cp -p "$stage/access.pub" "$stage/workspace.pub"
    mv "$stage/workspace.pub" "$workspace/access.pub"
    mv "$stage/access.pub" "$identity/access.pub"
}
stage=$(mktemp -d "$root/.tls.XXXXXX")
trap 'rm -rf "$stage"' EXIT

if [ -f "$root/tls/.ready" ]; then
    chmod 755 "$root/tls" "$root/tls/"*/
    ensure_access_keys
    exit 0
fi

openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -noenc \
    -days 3650 -subj '/CN=Cellestial Local CA' \
    -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign,cRLSign' \
    -keyout "$stage/ca.key" -out "$stage/ca.crt"
for service in identity workspace environments onlineconf bff; do
    dir="$stage/$service"
    dns="$service.internal.cellestial.ru"
    mkdir "$dir"
    openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -noenc \
        -subj "/CN=$dns" -keyout "$dir/tls.key" -out "$stage/request.csr"
    usages=serverAuth,clientAuth
    if [ "$service" = bff ]; then usages=clientAuth; fi
    printf 'subjectAltName=DNS:%s\nextendedKeyUsage=%s\nkeyUsage=critical,digitalSignature\n' \
        "$dns" "$usages" > "$stage/extensions"
    openssl x509 -req -in "$stage/request.csr" -CA "$stage/ca.crt" -CAkey "$stage/ca.key" \
        -CAcreateserial -days 3650 -extfile "$stage/extensions" -out "$dir/tls.crt"
    cp "$stage/ca.crt" "$dir/ca.crt"
    if [ "$service" = bff ]; then
        chown "${LOCAL_UID:-1000}:${LOCAL_GID:-1000}" "$dir" "$dir"/*
    else
        chown -R 10001:10001 "$dir"
    fi
    chmod 755 "$dir"
done
cp "$stage/ca.key" "$stage/environments/ca.key"
chown 10001:10001 "$stage/environments/ca.key"
rm -f "$stage/ca.key" "$stage/ca.crt" "$stage/ca.srl" "$stage/request.csr" "$stage/extensions"
mkdir -p "$root/tls"
chmod 755 "$root/tls"
for service in identity workspace environments onlineconf bff; do
    mkdir -p "$root/tls/$service"
    chmod 755 "$root/tls/$service"
    cp -p "$stage/$service/"* "$root/tls/$service/"
done
ensure_access_keys
touch "$root/tls/.ready"
