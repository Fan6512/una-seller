#!/usr/bin/env bash
# Outputs GitHub Actions booleans and the strongest required Windows QA tier
# given git diff --name-only on stdin. Unknown paths fail closed.
set -euo pipefail

backend=false
desktop=false
extension=false
persistence=false
windows=false
windows_mode=none
windows_priority=0

mark_windows() {
  local mode="$1"
  local priority=0
  windows=true
  case "$mode" in
    check_only) priority=1 ;;
    test_nsis) priority=2 ;;
    signed_smoke) priority=3 ;;
    *) printf 'Unknown Windows QA mode: %s\n' "$mode" >&2; exit 2 ;;
  esac
  if (( priority > windows_priority )); then
    windows_priority="$priority"
    windows_mode="$mode"
  fi
}

while IFS= read -r path; do
  [[ -n "$path" ]] || continue
  case "$path" in
    backend/*) backend=true ;;
    # The root shell owns Tauri window lifecycle wiring; validate it in the Windows host.
    apps/desktop/src/App.tsx)
      desktop=true
      mark_windows test_nsis
      ;;
    apps/desktop/src/*|apps/desktop/tests/*) desktop=true ;;
    apps/desktop/src-tauri/src/*|apps/desktop/src-tauri/Cargo.toml|apps/desktop/src-tauri/Cargo.lock|apps/desktop/src-tauri/build.rs|apps/desktop/package.json|apps/desktop/package-lock.json)
      desktop=true
      mark_windows check_only
      ;;
    apps/desktop/src-tauri/tauri.conf.json|apps/desktop/src-tauri/capabilities/*|apps/desktop/src-tauri/icons/*|apps/desktop/src-tauri/nsis/*|apps/desktop/src-tauri/installer/*|apps/desktop/src-tauri/windows/*|apps/desktop/src-tauri/*.nsi)
      desktop=true
      mark_windows test_nsis
      ;;
    apps/desktop/src-tauri/*)
      desktop=true
      mark_windows test_nsis
      ;;
    apps/desktop/*)
      desktop=true
      mark_windows signed_smoke
      ;;
    apps/browser-extension/*) extension=true ;;
    .github/workflows/ci.yml)
      backend=true
      desktop=true
      extension=true
      ;;
    .github/workflows/windows-desktop.yml)
      backend=true
      desktop=true
      extension=true
      mark_windows signed_smoke
      ;;
    .github/workflows/*)
      backend=true
      desktop=true
      extension=true
      mark_windows signed_smoke
      ;;
    scripts/ci/*)
      backend=true
      desktop=true
      extension=true
      mark_windows check_only
      ;;
    docs/*|research/*|.ai/*|*.md|.gitignore) ;;
    deploy/una-seller/desktop*|deploy/una-seller/*updater*|deploy/una-seller/*ota*)
      backend=true
      mark_windows signed_smoke
      ;;
    *)
      backend=true
      desktop=true
      extension=true
      mark_windows signed_smoke
      ;;
  esac
  case "$path" in
    backend/migrations/*|backend/internal/collections/*|backend/internal/notifications/*|backend/internal/meli/order_notifications*|backend/internal/meli/order_coordination*|backend/internal/meli/order_write*|backend/internal/meli/order_shipment*|backend/internal/meli/orders.go|backend/internal/meli/order_billing*|backend/internal/meli/listing_lease_restart_integration_test.go|backend/internal/meli/import_copy*|backend/internal/meli/import_selected_segment*|backend/internal/media/*) persistence=true ;;
  esac
done

printf 'backend=%s\ndesktop=%s\nextension=%s\npersistence=%s\nwindows=%s\nwindows_mode=%s\n' \
  "$backend" "$desktop" "$extension" "$persistence" "$windows" "$windows_mode"
