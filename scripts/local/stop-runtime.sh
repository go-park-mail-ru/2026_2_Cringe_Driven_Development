#!/bin/sh
# Останавливает локальные runtime-контейнеры и освобождает общую runtime-сеть для Compose.
set -eu
project=$(docker compose config --format json | python3 -c 'import json, sys; print(json.load(sys.stdin)["name"])')
label="ru.cellestial.local-runtime=$project"
for kind in server kernel; do
    containers=$(docker ps -aq --filter "label=$label" --filter "label=ru.cellestial.local-kind=$kind")
    if [ -n "$containers" ]; then
        # Docker выводит по одному идентификатору ресурса на строку.
        docker rm -f $containers
    fi
done
volumes=$(docker volume ls -q --filter "label=$label")
if [ -n "$volumes" ]; then docker volume rm $volumes; fi
networks=$(docker network ls -q --filter "label=$label")
if [ -n "$networks" ]; then docker network rm $networks; fi
