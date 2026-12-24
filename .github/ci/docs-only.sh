#!/usr/bin/env bash
# Print "docs" only with positive evidence; anything uncertain runs full CI.
set -euo pipefail

full() { echo full; exit 0; }
event=${1:-}
base=${2:-}
head=${3:-}
[[ "$event" == pull_request ]] || full
[[ "$base" =~ ^[0-9a-f]{40}$ && "$head" =~ ^[0-9a-f]{40}$ ]] || full

# The checkout must be the actual PR merge commit being validated, not just
# the head branch or a stale/unknown base. Do not trust a PR file-list API.
parents=$(git rev-list --parents -n 1 HEAD) || full
read -r actual first second extra <<< "$parents"
[[ -n "$actual" && "$first" == "$base" && "$second" == "$head" && -z "$extra" ]] || full

tmp=$(mktemp -d) || full
trap 'rm -rf "$tmp"' EXIT
# The policy comes from the base, not a candidate's attempt to edit the list.
git show "$base:.github/ci/docs-only-paths.txt" > "$tmp/allowlist" || full
mapfile -t allowed < "$tmp/allowlist"
(( ${#allowed[@]} > 0 )) || full

# Raw records are NUL framed. Accept only content modifications of regular
# non-executable files. Adds/deletes/renames/type or mode changes run full.
git diff --raw --no-abbrev --no-ext-diff --no-textconv --ignore-submodules=none --no-renames -z "$base" HEAD -- > "$tmp/diff" || full
seen=0
while IFS= read -r -d '' record; do
    IFS= read -r -d '' path || full
    [[ "$record" =~ ^:100644\ 100644\ [0-9a-f]{40}\ [0-9a-f]{40}\ M$ ]] || full
    matched=false
    for name in "${allowed[@]}"; do
        [[ "$path" != "$name" ]] || matched=true
    done
    [[ "$matched" == true ]] || full
    seen=1
done < "$tmp/diff"
[[ -z "$record" ]] || full
(( seen )) || full
echo docs
