#!/bin/sh
set -eu
umask 077

CONF=/etc/telemt/config.toml
UID_GID=65532:65532
rand_hex() { head -c "$1" /dev/urandom | od -An -tx1 | tr -d ' \n'; }

mkdir -p /etc/telemt

# Validate before creating or changing a config. Empty means preserve its value.
validate_boolean() {
  case "$2" in
    true|false|'') ;;
    *) echo "$1 must be true, false or empty" >&2; exit 1 ;;
  esac
}
edge=${TELEMT_RUNTIME_EDGE_ENABLED:-}
minimal=${TELEMT_MINIMAL_RUNTIME_ENABLED:-}
validate_boolean TELEMT_RUNTIME_EDGE_ENABLED "$edge"
validate_boolean TELEMT_MINIMAL_RUNTIME_ENABLED "$minimal"

for limit in "${TELEMT_MAX_TCP_CONNS:-}" "${TELEMT_MAX_UNIQUE_IPS:-}"; do
  [ -n "$limit" ] || continue
  case $limit in
    *[!0-9]*|0*) echo "TELEMT_MAX_TCP_CONNS/TELEMT_MAX_UNIQUE_IPS must be positive integers without leading zeros" >&2; exit 1 ;;
  esac
done

soft=${TELEMT_RELAY_IDLE_SOFT_SECS:-}
hard=${TELEMT_RELAY_IDLE_HARD_SECS:-}
grace=${TELEMT_RELAY_IDLE_GRACE_SECS:-}
for seconds in "$soft" "$hard" "$grace"; do
  case $seconds in
    *[!0-9]*|0?*) echo "Invalid relay idle seconds" >&2; exit 1 ;;
  esac
  if [ "${#seconds}" -gt 18 ]; then
    echo "Relay idle seconds exceed the supported range" >&2
    exit 1
  fi
done
if [ "$soft" = 0 ] || [ "$hard" = 0 ]; then
  echo "Relay soft and hard idle limits must be positive" >&2
  exit 1
fi

# Match an exact table name, leaving nested tables and per-user settings intact.
set_value() {
  section=$1 key=$2 value=$3
  [ -n "$value" ] || return 0
  awk -v section="$section" -v key="$key" -v value="$value" '
    /^[[:space:]]*\[/ {
      if (inside && !written) { print key " = " value; written=1 }
      header=$0
      sub(/^[[:space:]]*/, "", header)
      sub(/[[:space:]]*(#.*)?$/, "", header)
      inside=(header == "[" section "]")
      if (inside) found=1
    }
    inside && $0 ~ "^[[:space:]]*" key "[[:space:]]*=" {
      if (!written) print key " = " value
      written=1
      next
    }
    { print }
    END {
      if (!found) print "\n[" section "]"
      if (!written) print key " = " value
    }
  ' "$CONF" > "$CONF.tmp"
  mv "$CONF.tmp" "$CONF"
}

# Stage all edits on the same filesystem. Invalid overrides must not corrupt a live config.
original=$CONF
CONF=$(mktemp "$original.XXXXXX")
trap 'rm -f "$CONF" "$CONF.tmp"' EXIT

# First start: create config with a random API token, the first user and the public domain
if [ -f "$original" ]; then
  cp "$original" "$CONF"
else
  user=${TELEMT_ADMIN_USER:-admin}
  case $user in *[!A-Za-z0-9_.-]*) echo "TELEMT_ADMIN_USER: allowed chars are A-Za-z0-9_.-" >&2; exit 1 ;; esac
  domain=${TELEMT_DOMAIN:-}
  [ -n "$domain" ] || { echo "TELEMT_DOMAIN is required (the SNI domain the https container routes to this service)" >&2; exit 1; }
  case $domain in *[!A-Za-z0-9_.-]*) echo "TELEMT_DOMAIN: allowed chars are A-Za-z0-9_.-" >&2; exit 1 ;; esac
  sed -e "s/__API_TOKEN__/$(rand_hex 24)/" \
      -e "s/__ADMIN_USER__/$user/" \
      -e "s/__ADMIN_SECRET__/$(rand_hex 16)/" \
      -e "s/__TLS_DOMAIN__/$domain/g" \
      /opt/config.example.toml > "$CONF"
fi

# Optional fixed API token from the environment (keeps it out of the config-reading path of telemt-users.sh)
if [ -n "${TELEMT_API_TOKEN:-}" ]; then
  case $TELEMT_API_TOKEN in *[!A-Za-z0-9._-]*) echo "TELEMT_API_TOKEN: allowed chars are A-Za-z0-9._-" >&2; exit 1 ;; esac
  sed -i "s/^auth_header *=.*/auth_header = \"$TELEMT_API_TOKEN\"/" "$CONF"
fi

set_value server.api runtime_edge_enabled "$edge"
set_value server.api minimal_runtime_enabled "$minimal"
set_value access user_max_tcp_conns_global_each "${TELEMT_MAX_TCP_CONNS:-}"
set_value access user_max_unique_ips_global_each "${TELEMT_MAX_UNIQUE_IPS:-}"

if [ -n "$soft$hard$grace" ]; then
  set_value timeouts relay_client_idle_soft_secs "$soft"
  set_value timeouts relay_client_idle_hard_secs "$hard"
  set_value timeouts relay_idle_grace_after_downstream_activity_secs "$grace"
  # Use Telemt 3.5.17 defaults for missing keys when only some overrides are set.
  awk '
    BEGIN { soft=120; hard=360; grace=30 }
    /^[[:space:]]*\[/ { inside=($0 ~ /^[[:space:]]*\[timeouts\][[:space:]]*(#.*)?$/) }
    inside {
      sub(/#.*/, "")
      gsub(/[[:space:]]/, "")
      split($0, pair, "=")
      gsub(/_/, "", pair[2])
      if (pair[1]=="relay_client_idle_soft_secs") soft=pair[2]+0
      if (pair[1]=="relay_client_idle_hard_secs") hard=pair[2]+0
      if (pair[1]=="relay_idle_grace_after_downstream_activity_secs") grace=pair[2]+0
    }
    END { exit !(soft > 0 && soft <= hard && grace >= 0 && grace <= hard) }
  ' "$CONF" || { echo "Invalid relay idle limits: hard must cover soft and grace" >&2; exit 1; }
fi

chown "$UID_GID" "$CONF"
chmod 600 "$CONF"
mv "$CONF" "$original"
trap - EXIT

# telemt runs as nonroot and rewrites config.toml via temp file + rename inside this directory
chown -R "$UID_GID" /etc/telemt

# Swarm can mount tmpfs with the image directory's 0755 root:root ownership.
# Prepare the writable runtime directory before dropping privileges.
mkdir -p /run/telemt
chown "$UID_GID" /run/telemt

exec su-exec "$UID_GID" /app/telemt "$@"
