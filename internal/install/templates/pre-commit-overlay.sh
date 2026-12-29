#!/usr/bin/env sh
# dfs-overlay-hook-version: 4
# Overlay pre-commit proxy (private <git-dir> state, never tracked).
# Calls the dfs-cli on PATH — nothing is vendored into the repository.
set -u

DFS_CLI="__DFS_CLI_BIN__"
UPSTREAM_HOOK_REL="__UPSTREAM_HOOK_REL__"
UPSTREAM_HOOK="__UPSTREAM_HOOK__"

if [ -x "$DFS_CLI" ] || command -v "$DFS_CLI" >/dev/null 2>&1; then
    CLI_BIN="$DFS_CLI"
elif command -v dfs-cli >/dev/null 2>&1; then
    CLI_BIN="dfs-cli"
else
    printf '[dfs/pre-commit] ERROR: dfs-cli executable not found (%s); failing closed.\n' "$DFS_CLI" >&2
    exit 1
fi

"$CLI_BIN" check --mode pre-commit
rc=$?
if [ "$rc" -ne 0 ]; then
    exit "$rc"
fi

RESOLVED_UPSTREAM=""
if [ -n "$UPSTREAM_HOOK_REL" ]; then
    REPO_TOP="$(git rev-parse --show-toplevel 2>/dev/null || pwd)"
    RESOLVED_UPSTREAM="$REPO_TOP/$UPSTREAM_HOOK_REL"
elif [ -n "$UPSTREAM_HOOK" ]; then
    RESOLVED_UPSTREAM="$UPSTREAM_HOOK"
fi

if [ -n "$RESOLVED_UPSTREAM" ]; then
    if [ -f "$RESOLVED_UPSTREAM" ]; then
        if [ -x "$RESOLVED_UPSTREAM" ]; then
            "$RESOLVED_UPSTREAM" "$@"
        else
            sh "$RESOLVED_UPSTREAM" "$@"
        fi
        exit $?
    else
        printf '[dfs/pre-commit] WARN: recorded upstream hook missing (%s); skipped.\n' "$RESOLVED_UPSTREAM" >&2
    fi
fi

exit 0
