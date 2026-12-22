#!/usr/bin/env bash
# Source from the backend directory. Unknown base or lookup failure is fatal,
# not equivalent to an absent fixture. No platform or production access.
specialist_base_init() {
  local base="$1"
  if [[ ! "$base" =~ ^[0-9a-f]{40}$ ]] ||
     ! git fetch --no-tags --depth=1 origin "$base" ||
     [[ "$(git cat-file -t "$base" 2>/dev/null)" != commit ]]; then
    echo "Cannot verify specialist fixture inventory at compare base" >&2
    exit 2
  fi
  SPECIALIST_BASE="$base"
}

# 0 = required and present; 1 = proven absent on both trees, unrelated PR;
# 2 (fatal) = incomplete evidence, including deletion of a required fixture.
specialist_required() {
  local pr="$1" number="$2" file="$3" found
  if [[ ! -v SPECIALIST_BASE ]] ||
     ! found="$(git ls-tree --full-tree -r --name-only "$SPECIALIST_BASE" -- "backend/$file")"; then
    echo "Cannot inspect specialist fixture at compare base: $file" >&2
    exit 2
  fi
  if [[ -n "$found" && "$found" != "backend/$file" ]]; then
    echo "Unexpected specialist fixture inventory: $file" >&2
    exit 2
  fi
  if [[ "$pr" == "$number" || -n "$found" || -e "$file" || -L "$file" ]]; then
    if [[ ! -f "$file" || -L "$file" ]]; then
      echo "Missing or invalid required specialist fixture: $file" >&2
      exit 2
    fi
    return 0
  fi
  return 1
}
