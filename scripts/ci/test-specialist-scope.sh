#!/usr/bin/env bash
set -euo pipefail
helper="$(cd "$(dirname "$0")" && pwd)/require-specialist.sh"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
git init -q "$tmp/origin"
mkdir -p "$tmp/origin/backend/internal"
printf 'fixture\n' > "$tmp/origin/backend/internal/required_test.go"
git -C "$tmp/origin" add .
git -C "$tmp/origin" -c user.name=CI -c user.email=ci@example.invalid commit -qm base
base="$(git -C "$tmp/origin" rev-parse HEAD)"
git clone -q "$tmp/origin" "$tmp/candidate"
cd "$tmp/candidate/backend"
count=0
run_case() {
  local name="$1" expected="$2" compare="$3" pr="$4" file="$5" fault="$6" actual=0 output
  output="$(bash -c '
    set -euo pipefail
    source "$1"
    if [[ "$5" == lookup ]]; then
      git() { if [[ "$1" == ls-tree ]]; then return 99; fi; command git "$@"; }
    fi
    if [[ "$5" == fetch ]]; then
      git() { if [[ "$1" == fetch ]]; then return 99; fi; command git "$@"; }
    fi
    specialist_base_init "$2"
    if specialist_required "$3" 295 "$4"; then exit 0; else exit 1; fi
  ' bash "$helper" "$compare" "$pr" "$file" "$fault" 2>&1)" || actual=$?
  if [[ "$actual" != "$expected" ]]; then
    printf 'FAIL %s: expected %s, got %s\n%s\n' "$name" "$expected" "$actual" "$output" >&2
    exit 1
  fi
  count=$((count+1))
  printf 'PASS %s\n' "$name"
}
run_case base_present 0 "$base" 296 internal/required_test.go none
run_case proven_absent 1 "$base" 296 internal/absent_test.go none
printf 'new fixture\n' > internal/new_test.go
run_case source_present 0 "$base" 296 internal/new_test.go none
run_case pr_required_missing 2 "$base" 295 internal/absent_test.go none
rm internal/required_test.go
run_case base_fixture_deleted 2 "$base" 296 internal/required_test.go none
run_case unknown_base 2 0000000000000000000000000000000000000000 296 internal/absent_test.go none
run_case malformed_base 2 invalid 296 internal/absent_test.go none
run_case fetch_failure_even_with_local_base 2 "$base" 296 internal/absent_test.go fetch
run_case lookup_failure 2 "$base" 296 internal/absent_test.go lookup
ln -s new_test.go internal/required_test.go
run_case symlink_replacement 2 "$base" 296 internal/required_test.go none
printf '%s specialist scope checks PASS\n' "$count"
