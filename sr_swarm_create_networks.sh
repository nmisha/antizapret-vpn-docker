#!/bin/sh
set -eu

# Only a manager can reliably discover an overlay before its first local task.
if [ "$(docker info --format '{{.Swarm.ControlAvailable}}')" != true ]; then
    echo 'Создание сети crowdsec требует Swarm manager.' >&2
    exit 1
fi

names=$(docker network ls --filter 'name=^crowdsec$' --format '{{.Name}}')
if [ -z "$names" ]; then
    docker network create --driver overlay --attachable --opt encrypted \
        --opt com.docker.network.driver.mtu=1400 crowdsec
fi

# Docker may represent --opt encrypted with an empty value.
settings=$(docker network inspect crowdsec --format '{{.Driver}} {{.Scope}} {{.Attachable}} {{index .Options "com.docker.network.driver.mtu"}}{{range $key, $value := .Options}}{{if eq $key "encrypted"}} encrypted={{$value}}{{end}}{{end}}')
case "$settings" in
    'overlay swarm true 1400 encrypted='|'overlay swarm true 1400 encrypted=true') ;;
    *)
        echo "Сеть crowdsec имеет несовместимые параметры ($settings). Проверьте docker network inspect crowdsec. Сеть не удалена." >&2
        exit 1 ;;
esac
