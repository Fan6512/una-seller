#!/usr/bin/env bash
# Offline only: real Linux flock, synthetic foreground children, no database.
set -euo pipefail
gate=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/wh-b1b-host-gate.sh
dir=$(mktemp -d)
children=()
cleanup() {
    for pid in "${children[@]}"; do kill "$pid" 2>/dev/null || true; done
    wait || true
    rm -rf -- "$dir"
}
trap cleanup EXIT
expect() {
    local want=$1 rc=0
    shift
    "$@" || rc=$?
    [[ "$rc" == "$want" ]] || { echo "expected $want got $rc" >&2; exit 1; }
}
expect 78 "$gate" "$dir" api -- true
touch "$dir/api.lock" "$dir/maintenance.lock"
hold() {
    "$gate" "$dir" "$1" -- bash -c 'touch "$1"; exec sleep 20' _ "$dir/ready-$1" &
    children+=("$!")
    for ((i=0;i<100;i++)); do
        [[ -f "$dir/ready-$1" ]] && return 0
        sleep 0.02
    done
    echo "holder failed to start" >&2
    exit 1
}
release() {
    local pid="${children[-1]}"
    kill "$pid"
    wait "$pid" || true
    unset 'children[-1]'
}
hold api
expect 75 "$gate" "$dir" api -- true
expect 0 "$gate" "$dir" maintenance -- true
expect 75 "$gate" "$dir" migration -- true
release
hold maintenance
expect 75 "$gate" "$dir" maintenance -- true
expect 75 "$gate" "$dir" backup -- true
expect 75 "$gate" "$dir" migration -- true
expect 0 "$gate" "$dir" api -- true
release
hold migration
expect 75 "$gate" "$dir" api -- true
expect 75 "$gate" "$dir" backup -- true
expect 75 "$gate" "$dir" migration -- true
release
expect 0 "$gate" "$dir" migration -- true
expect 0 "$gate" "$dir" api -- true
expect 0 "$gate" "$dir" backup -- true
echo "B1B host gate: PASS"
