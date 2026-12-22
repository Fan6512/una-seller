#!/usr/bin/env bash
# Isolated B1B host-gate candidate. No installation or production invocation.
set -euo pipefail

if [[ $# -lt 4 || "$3" != -- || "$1" != /* ]]; then
    echo "usage: wh-b1b-host-gate ABSOLUTE_LOCK_DIR api|maintenance|backup|migration -- foreground-command [args...]" >&2
    exit 64
fi
lock_dir=$1
mode=$2
shift 3

# Provision once in a root-managed local directory; do not unlink/recreate
# lock files while any service is running. No automatic creation or fallback.
for path in "$lock_dir" "$lock_dir/api.lock" "$lock_dir/maintenance.lock"; do
    if [[ -L "$path" ]]; then
        echo "B1B lock path must not be a symlink" >&2
        exit 78
    fi
done
if [[ ! -d "$lock_dir" || ! -f "$lock_dir/api.lock" || ! -f "$lock_dir/maintenance.lock" ]]; then
    echo "B1B lock directory is not provisioned" >&2
    exit 78
fi
# No fork: the lock survives exec and is inherited by foreground children.
# All managed commands must remain foreground; systemd must stop their cgroup.
case "$mode" in
    api)
        exec flock -F -n -E 75 "$lock_dir/api.lock" "$@"
        ;;
    maintenance|backup)
        exec flock -F -n -E 75 "$lock_dir/maintenance.lock" "$@"
        ;;
    migration)
        # Fixed acquisition order: refuse while either API or maintenance
        # is active; hold both until the foreground migration exits.
        exec flock -F -n -E 75 "$lock_dir/api.lock" \
            flock -F -n -E 75 "$lock_dir/maintenance.lock" "$@"
        ;;
    *)
        echo "unsupported B1B gate mode" >&2
        exit 64
        ;;
esac
