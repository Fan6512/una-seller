#!/usr/bin/env bash
# Diagnostic only; the existing required CI remains authoritative.
set -euo pipefail
[[ "$SCOPE_RESULT" == success ]]
for scope in "$BACKEND" "$DESKTOP" "$WB_D33" "$WB_D34B" "$PERSISTENCE"; do
  [[ "$scope" == true || "$scope" == false ]]
done
# Specialist flags cannot require backend jobs while backend is excluded.
if [[ "$BACKEND" == false && ( "$WB_D33" == true || "$WB_D34B" == true || "$PERSISTENCE" == true ) ]]; then
  echo 'Inconsistent backend scope' >&2
  exit 1
fi
check() {
  local name="$1" expected="$2" result="$3"
  if [[ "$result" != "$expected" ]]; then
    echo "$name: expected $expected, received $result" >&2
    exit 1
  fi
}
expected=skipped
if [[ "$BACKEND" == true ]]; then expected=success; fi
check core "$expected" "$CORE"
check wh_claims "$expected" "$WH_CLAIMS"
check meli_race "$expected" "$MELI_RACE"
check media_s3 "$expected" "$MEDIA_S3"
check pg_guards "$expected" "$PG_GUARDS"
expected=skipped
if [[ "$BACKEND" == true && "$WB_D34B" == true ]]; then expected=success; fi
check wb_pacing "$expected" "$WB_PACING"
expected=skipped
if [[ "$BACKEND" == true && ( "$WB_D33" == true || "$WB_D34B" == true ) ]]; then expected=success; fi
check wb_pg "$expected" "$WB_PG"
expected=skipped
if [[ "$BACKEND" == true && "$PERSISTENCE" == true ]]; then expected=success; fi
check restart "$expected" "$RESTART"
expected=skipped
if [[ "$DESKTOP" == true ]]; then expected=success; fi
check desktop_tests "$expected" "$DESKTOP_TESTS"
check desktop_build "$expected" "$DESKTOP_BUILD"
echo "Shadow scope and job results match; existing CI remains authoritative."
