#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

# Exercise both normal and file-backed invocation for every case.
tmp_classifier="$(mktemp)"
trap 'rm -f "$tmp_classifier"' EXIT
cp changed-scopes.sh "$tmp_classifier"
checks=0

expect() {
  local files="$1" desired="$2" actual file_backed
  actual=$(printf '%s\n' "$files" | bash changed-scopes.sh)
  file_backed=$(printf '%s\n' "$files" | bash "$tmp_classifier")
  if [[ "$actual" != "$desired" || "$file_backed" != "$desired" ]]; then
    printf 'FAIL: %s\nexpected:\n%s\nnormal:\n%s\nfile-backed:\n%s\n' "$files" "$desired" "$actual" "$file_backed" >&2
    exit 1
  fi
  ((checks += 1))
}

expect 'docs/architecture/DELIVERY.md' $'backend=false\ndesktop=false\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none'
expect 'apps/desktop/src/App.tsx' 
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

expect 'backend/internal/media/copy_worker.go' $'backend=true\ndesktop=false\nextension=false\npersistence=true\nwindows=false\nwindows_mode=none'
expect 'backend/internal/media/copy_worker_committed_test.go' $'backend=true\ndesktop=false\nextension=false\npersistence=true\nwindows=false\nwindows_mode=none'

expect 'backend/cmd/api/main.go' $'backend=true\ndesktop=false\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none'

printf '%d scope checks PASS (both invocation forms)\n' "$checks"
backend=false\ndesktop=true\nextension=false\npersistence=false\nwindows=true\nwindows_mode=test_nsis'
expect 'apps/desktop/src/PublishedListingsPage.tsx' 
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

expect 'backend/internal/media/copy_worker.go' $'backend=true\ndesktop=false\nextension=false\npersistence=true\nwindows=false\nwindows_mode=none'
expect 'backend/internal/media/copy_worker_committed_test.go' $'backend=true\ndesktop=false\nextension=false\npersistence=true\nwindows=false\nwindows_mode=none'

expect 'backend/cmd/api/main.go' $'backend=true\ndesktop=false\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none'

printf '%d scope checks PASS (both invocation forms)\n' "$checks"
backend=false\ndesktop=true\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none'
expect 'apps/desktop/src/WorkingDraftEditor.tsx' 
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

expect 'backend/internal/media/copy_worker.go' $'backend=true\ndesktop=false\nextension=false\npersistence=true\nwindows=false\nwindows_mode=none'
expect 'backend/internal/media/copy_worker_committed_test.go' $'backend=true\ndesktop=false\nextension=false\npersistence=true\nwindows=false\nwindows_mode=none'

expect 'backend/cmd/api/main.go' $'backend=true\ndesktop=false\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none'

printf '%d scope checks PASS (both invocation forms)\n' "$checks"
backend=false\ndesktop=true\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none'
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

expect 'backend/internal/media/copy_worker.go' $'backend=true\ndesktop=false\nextension=false\npersistence=true\nwindows=false\nwindows_mode=none'
expect 'backend/internal/media/copy_worker_committed_test.go' $'backend=true\ndesktop=false\nextension=false\npersistence=true\nwindows=false\nwindows_mode=none'

expect 'backend/cmd/api/main.go' $'backend=true\ndesktop=false\nextension=false\npersistence=false\nwindows=false\nwindows_mode=none'

printf '%d scope checks PASS (both invocation forms)\n' "$checks"
