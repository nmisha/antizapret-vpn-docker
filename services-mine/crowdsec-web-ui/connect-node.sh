#!/bin/sh
set -eu
case "${1:-}" in
    local|world) alias_name=lapi-$1 ;;
    *) echo 'Usage: sh connect-node.sh local|world' >&2; exit 2 ;;
esac

# Connect after local startup. A worker need not list the overlay beforehand.
id=$(docker container inspect --format '{{.Id}}' crowdsec)
aliases=$(docker container inspect --format '{{with index .NetworkSettings.Networks "crowdsec"}}connected {{range .Aliases}}{{.}} {{end}}{{end}}' "$id")
case " $aliases " in
    "  ") docker network connect --alias "$alias_name" crowdsec "$id" ;;
    *" $alias_name "*) exit 0 ;;
    *) echo "Контейнер уже в сети crowdsec без ожидаемого имени $alias_name. Проверьте подключение." >&2; exit 1 ;;
esac
