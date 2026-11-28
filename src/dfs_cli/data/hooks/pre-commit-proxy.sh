#!/usr/bin/env sh
# dfs-overlay-hook-version: 1
# Overlay pre-commit proxy (private .git/ state, never tracked).
# Order: fast local leak-check first, then forward to upstream hook if present.
set -u

DFS_CLI="__DFS_CLI_BIN__"
UPSTREAM_HOOK="__UPSTREAM_HOOK__"

if [ -x "$DFS_CLI" ] || command -v "$DFS_CLI" >/dev/null 2>&1; then
    "$DFS_CLI" leak-check --staged
    rc=$?
    if [ "$rc" -ne 0 ]; then
        exit "$rc"
    fi
elif command -v dfs-cli >/dev/null 2>&1; then
    dfs-cli leak-check --staged
    rc=$?
    if [ "$rc" -ne 0 ]; then
        exit "$rc"
    fi
else
    printf '[overlay/pre-commit] ERROR: dfs-cli executable not found (%s); failing closed.\n' "$DFS_CLI" >&2
    exit 2
fi

if [ -n "$UPSTREAM_HOOK" ]; then
    if [ -f "$UPSTREAM_HOOK" ]; then
        if [ -x "$UPSTREAM_HOOK" ]; then
            "$UPSTREAM_HOOK" "$@"
        else
            sh "$UPSTREAM_HOOK" "$@"
        fi
        exit $?
    else
        printf '[overlay/pre-commit] WARN: recorded upstream hook missing (%s); skipped.\n' "$UPSTREAM_HOOK" >&2
    fi
fi

exit 0
