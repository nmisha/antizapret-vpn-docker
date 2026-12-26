#!/bin/sh
# Run in a disposable container with no production volumes.
set -eu
cd "$(dirname "$0")"
docker run --rm -i --network none --entrypoint /bin/sh \
  -v "$PWD/entrypoint.sh:/entrypoint.sh:ro" \
  -v "$PWD/config.example.toml:/opt/config.example.toml:ro" \
  "${1:-nmisha/antizapret-vpn-telemt:3.5.17-2}" -eu <<'TEST'
conf=/etc/telemt/config.toml
run() { sh /entrypoint.sh --version >/dev/null; }
export TELEMT_DOMAIN=test.invalid
run
grep -qx 'relay_client_idle_hard_secs = 3600' "$conf"
sed -i '/^\[timeouts\]/,/^$/d' "$conf"
cat >> "$conf" <<'TOML'
[access.user_max_unique_ips]
admin = 5
[web.timeouts]
http_idle_secs = 75
TOML
cp "$conf" /tmp/original
export TELEMT_MAX_TCP_CONNS=40 TELEMT_MAX_UNIQUE_IPS=2
export TELEMT_RELAY_IDLE_SOFT_SECS=600 TELEMT_RELAY_IDLE_HARD_SECS=3600 TELEMT_RELAY_IDLE_GRACE_SECS=120
run
grep -qx 'relay_client_idle_soft_secs = 600' "$conf"
grep -qx 'relay_client_idle_hard_secs = 3600' "$conf"
grep -qx 'relay_idle_grace_after_downstream_activity_secs = 120' "$conf"
head -n "$(wc -l < /tmp/original)" "$conf" | cmp - /tmp/original
cp "$conf" /tmp/once
run
cmp /tmp/once "$conf"
for bad in 0 599 09 abc; do
  if TELEMT_RELAY_IDLE_HARD_SECS="$bad" run 2>/dev/null; then exit 1; fi
  cmp /tmp/once "$conf"
done
export TELEMT_RELAY_IDLE_SOFT_SECS='' TELEMT_RELAY_IDLE_HARD_SECS=7200 TELEMT_RELAY_IDLE_GRACE_SECS=0
run
grep -qx 'relay_client_idle_soft_secs = 600' "$conf"
grep -qx 'relay_client_idle_hard_secs = 7200' "$conf"
grep -qx 'relay_idle_grace_after_downstream_activity_secs = 0' "$conf"
echo 'Telemt entrypoint tests passed'
TEST
