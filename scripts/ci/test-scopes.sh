#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

expect() {
  local files="$1" desired="$2" actual
  actual=$(printf '%s\n' "$files" | bash changed-scopes.sh)
  if [[ "$actual" != "$desired" ]]; then
    printf 'FAIL: %s\nexpected:\n%s\ngot:\n%s\n' "$files" "$desired" "$actual" >&2
    exit 1
  fi
}

expect 'docs/architecture/DELIVERY.md' $'backend=false\ndesktop=false\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none'
expect 'apps/desktop/src/App.tsx' $'backend=false\ndesktop=true\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none'
expect 'apps/desktop/src/PublishedListingsPage.tsx' $'backend=false\ndesktop=true\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none'
expect 'apps/desktop/src/publishedListings.css' $'backend=false\ndesktop=true\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none'
expect 'backend/internal/httpapi/orders.go' $'backend=true\ndesktop=false\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none'
expect 'backend/migrations/0005_meli_order_purchases.sql' $'backend=true\ndesktop=false\nextension=false\npersistence=true\nwindows=false\nwindows_mode=none'
expect 'backend/internal/collections/collections.go' $'backend=true\ndesktop=false\nextension=false\npersistence=true\nwindows=false\nwindows_mode=none'
expect 'apps/browser-extension/content.js' $'backend=false\ndesktop=false\nextension=true\npersistence=false\nwindows=false\nwindows_mode=none'
expect $'apps/desktop/src/orders.ts\nbackend/internal/meli/orders.go' $'backend=true\ndesktop=true\nextension=false\npersistence=true\nwindows=false\nwindows_mode=none'
expect '.github/workflows/ci.yml' $'backend=true\ndesktop=true\nextension=true\npersistence=false\nwindows=false\nwindows_mode=none'
expect 'scripts/ci/changed-scopes.sh' $'backend=true\ndesktop=true\nextension=true\npersistence=false\nwindows=true\nwindows_mode=check_only'
expect 'scripts/ci/test-scopes.sh' $'backend=true\ndesktop=true\nextension=true\npersistence=false\nwindows=true\nwindows_mode=check_only'
expect 'unknown-root-config.toml' $'backend=true\ndesktop=true\nextension=true\npersistence=false\nwindows=true\nwindows_mode=signed_smoke'
expect '' $'backend=false\ndesktop=false\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none'
expect 'backend/internal/notifications/worker.go' $'backend=true\ndesktop=false\nextension=false\npersistence=true\nwindows=false\nwindows_mode=none'
expect 'backend/internal/meli/order_notifications.go' $'backend=true\ndesktop=false\nextension=false\npersistence=true\nwindows=false\nwindows_mode=none'
expect 'backend/internal/meli/order_coordination.go' $'backend=true\ndesktop=false\nextension=false\npersistence=true\nwindows=false\nwindows_mode=none'
expect 'apps/desktop/src-tauri/src/lib.rs' $'backend=false\ndesktop=true\nextension=false\npersistence=false\nwindows=true\nwindows_mode=check_only'
expect 'apps/desktop/src-tauri/Cargo.toml' $'backend=false\ndesktop=true\nextension=false\npersistence=false\nwindows=true\nwindows_mode=check_only'
expect 'apps/desktop/package-lock.json' $'backend=false\ndesktop=true\nextension=false\npersistence=false\nwindows=true\nwindows_mode=check_only'
expect 'apps/desktop/src-tauri/tauri.conf.json' $'backend=false\ndesktop=true\nextension=false\npersistence=false\nwindows=true\nwindows_mode=test_nsis'
expect 'apps/desktop/src-tauri/capabilities/default.json' $'backend=false\ndesktop=true\nextension=false\npersistence=false\nwindows=true\nwindows_mode=test_nsis'
expect '.github/workflows/windows-desktop.yml' $'backend=true\ndesktop=true\nextension=true\npersistence=false\nwindows=true\nwindows_mode=signed_smoke'
expect 'deploy/una-seller/desktop.env.example' $'backend=true\ndesktop=false\nextension=false\npersistence=false\nwindows=true\nwindows_mode=signed_smoke'
expect $'apps/desktop/src-tauri/src/lib.rs\napps/desktop/src-tauri/tauri.conf.json' $'backend=false\ndesktop=true\nextension=false\npersistence=false\nwindows=true\nwindows_mode=test_nsis'
expect $'apps/desktop/src-tauri/src/lib.rs\n.github/workflows/windows-desktop.yml' $'backend=true\ndesktop=true\nextension=true\npersistence=false\nwindows=true\nwindows_mode=signed_smoke'

# Exercise the same file-backed execution form used by Windows scope.
tmp_classifier="$(mktemp)"
trap 'rm -f "$tmp_classifier"' EXIT
cp changed-scopes.sh "$tmp_classifier"
actual="$(printf '%s\n' 'backend/cmd/api/main.go' | bash "$tmp_classifier")"
expected="$(printf 'backend=true\ndesktop=false\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none')"
if [[ "$actual" != "$expected" ]]; then
  printf 'FAIL: trusted classifier stdin forwarding\nexpected:\n%s\ngot:\n%s\n' "$expected" "$actual" >&2
  exit 1
fi

printf '27 scope checks PASS\n'
backend=true\ndesktop=false\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none'
if [[ "$actual" != "$expected" ]]; then
  printf 'FAIL: trusted classifier stdin forwarding\nexpected:\n%s\ngot:\n%s\n' "$expected" "$actual" >&2
  exit 1
fi

printf '27 scope checks PASS\n'
