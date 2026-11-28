#!/usr/bin/env bash
# Reusable gate runner: source this from a project-owned pre-commit hook.
# Usage:
#   ROOT="$(git rev-parse --show-toplevel 2>/dev/null || pwd)"
#   [ -f "$ROOT/.githooks/repo-checks.sh" ] && . "$ROOT/.githooks/repo-checks.sh" || exit 1

repo_checks_root="$(git rev-parse --show-toplevel 2>/dev/null || pwd)"

repo_checks_py=""
for cand in "$repo_checks_root"/.venv/Scripts/python.exe "$repo_checks_root"/.venv/bin/python; do
    if [ -x "$cand" ]; then repo_checks_py="$cand"; break; fi
done
[ -n "$repo_checks_py" ] || repo_checks_py="$(command -v python3 2>/dev/null || command -v python 2>/dev/null || true)"

if [ -z "$repo_checks_py" ]; then
    printf '[repo-checks] no python interpreter found; gates skipped\n' >&2
    return 0 2>/dev/null || exit 0
fi

if [ -f "$repo_checks_root/scripts/check_repo_hygiene.py" ]; then
    hyg_out="$("$repo_checks_py" -B "$repo_checks_root/scripts/check_repo_hygiene.py" --staged 2>&1)"
    if [ $? -ne 0 ]; then
        printf '%s\n' "$hyg_out" >&2
        printf '[repo-checks] hygiene gate failed\n' >&2
        return 1 2>/dev/null || exit 1
    fi
fi

if [ "${REPO_STRUCTURE_LOCAL:-0}" = "1" ] && \
   [ -f "$repo_checks_root/scripts/check_repo_structure.py" ] && \
   [ -n "$(git diff --cached --name-only --diff-filter=ACMR -- '*.py')" ]; then
    struct_out="$("$repo_checks_py" -B "$repo_checks_root/scripts/check_repo_structure.py" --all 2>&1)"
    if [ $? -ne 0 ]; then
        printf '%s\n' "$struct_out" >&2
        printf '[repo-checks] structure gate failed\n' >&2
        return 1 2>/dev/null || exit 1
    fi
fi

return 0 2>/dev/null || exit 0
