#!/bin/bash
set -euo pipefail
cd /root
cache=/var/lib/antizapret-firewall
action=${1:-}
mkdir -p "$cache"
exec 9>>"$cache/lock"
if [[ "$action" == --check ]]; then
    # A refresh already in progress owns the rules until it releases the lock.
    status=0
    flock -n -E 75 9 || status=$?
    case "$status" in
        0) ;;
        75) exit 0 ;;
        *) if (( status == 0 )); then
    printf '%s active\n' "$generation" > "$owner_file.tmp"
    mv -f -- "$owner_file.tmp" "$owner_file"
fi
exit "$status" ;;
    esac
else
    flock 9
fi
export FIREWALL_LOCK_HELD=1

read -r generation < /run/antizapret-firewall-generation
owner_file="$cache/applied-generation"
check_generation() {
    latest=0 state=
    if [[ -f "$owner_file" ]]; then
        read -r latest state < "$owner_file"
    fi
    if (( generation < latest )); then
        # A predecessor may observe the rules but must never change them.
        [[ "$action" != --check ]] || ./block.sh check
        exit
    fi
    if [[ "$generation" == "$latest" ]]; then
        [[ "$state" != cleared ]] || exit 0
    else
        [[ "$action" == --restore ]] || exit 0
    fi
}
check_generation

if [[ "$action" == --clear ]]; then
    # Keep the generation so an older task cannot restore after cleanup.
    printf '%s cleared\n' "$generation" > "$owner_file.tmp"
    ./block.sh clear
    mv -f -- "$owner_file.tmp" "$owner_file"
    exit 0
fi

if [[ "$action" == --check ]]; then
    ./block.sh check && exit 0
    echo 'Reapplying firewall rules from the last working lists' >&2
fi
case "$action" in ""|--restore|--check) ;; *) echo "Unknown action: $action" >&2; exit 2 ;; esac
staged=$(mktemp -d "$cache/.refresh.XXXXXX")
trap 'rm -rf -- "$staged"' EXIT

apply_family() {
    local family=$1 candidate=$2
    # Claim partial changes so shutdown can clean them after a failed first start.
    if [[ "$state" != active ]]; then
        printf '%s pending\n' "$generation" > "$owner_file.tmp" || return 1
        mv -f -- "$owner_file.tmp" "$owner_file" || return 1
    fi
    FIREWALL_FAMILY="$family" V4_FILE="$candidate" V6_FILE="$candidate" ./block.sh || return 1
    return 0
}

refresh_family() {
    local family=$1 url=$2 local_file=$3 candidate="$staged/v$1" saved="$cache/v$1"
    if [[ "$action" == --restore || "$action" == --check ]]; then
        if [[ -s "$saved" ]] && apply_family "$family" "$saved"; then return 0; fi
        [[ "$action" != --check ]] || return 1
        if [[ -s "$local_file" ]]; then
            cp -- "$local_file" "$candidate" || return 1
            if apply_family "$family" "$candidate"; then
                mv -f -- "$candidate" "$saved" || return 1
                return 0
            fi
        fi
    fi
    # Do not hold the shared lock over network I/O: shutdown must remain prompt.
    exec 9>&-
    local downloaded=0
    ./download.sh "$url" "$candidate" || downloaded=$?
    exec 9>>"$cache/lock"
    flock 9
    check_generation
    (( downloaded == 0 )) || return "$downloaded"
    apply_family "$family" "$candidate" || return 1
    mv -f -- "$candidate" "$saved"
}
status=0
refresh_family 4 "${V4_URL:-}" "$V4_FILE" || status=1
refresh_family 6 "${V6_URL:-}" "$V6_FILE" || status=1
if (( status == 0 )); then
    printf '%s active\n' "$generation" > "$owner_file.tmp"
    mv -f -- "$owner_file.tmp" "$owner_file"
fi
exit "$status"
