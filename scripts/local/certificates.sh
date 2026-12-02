#!/bin/sh
# Выпускает CA и сертификаты для локального стенда в отдельном каталоге каждого сервиса.
set -eu
umask 077

root=/output
if [ -f "$root/tls/.ready" ]; then
    chmod 755 "$root/tls" "$root/tls/"*/
    exit 0
fi
stage=$(mktemp -d "$root/.tls.XXXXXX")
trap 'rm -rf "$stage"' EXIT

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
touch "$root/tls/.ready"
