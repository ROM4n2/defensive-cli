"""Constants for Two-Zone repository governance (`overlay` default vs neutral `owned`)."""
from __future__ import annotations

import pathlib

OVERLAY_MODE = "overlay"
OWNED_MODE = "owned"

PRIVATE_ZONE_EXCLUDES = [
    ".dfs/",
    ".worktrees/",
]

SECRET_IGNORES = [
    "config.local.yaml",
    ".env",
    ".env.*",
    "*.env",
    "*.secret",
    "*.pem",
    "*.key",
    "*.local.json",
    "credentials.json",
]

IGNORE_HEADER = "# Sensitive credentials & local secrets"
EXCLUDE_PRIVATE_HEADER = "# Local private runtime state (never tracked)"
GITATTRIBUTES_HEADER = "# Deterministic LF line endings for hooks and shell scripts"
GITATTRIBUTES_LINES = [
    ".githooks/** text eol=lf",
    "*.sh text eol=lf",
]

RULES_SSOT_FILE = "AGENTS.md"
POINTER_FILE = "CLAUDE.md"
POINTER_BODY = (
    "@AGENTS.md\n"
    "<!-- Canonical rules live in AGENTS.md; read ./AGENTS.md directly if your runtime does not "
    "expand @imports. -->\n"
)

NEUTRAL_AGENTS_BODY = (
    "# Project Guidelines\n"
    "\n"
    "Keep stable repository rules, test commands, and architectural invariants here.\n"
    "\n"
    "## Verification\n"
    "- Run repository tests and static checks before opening a pull request.\n"
    "- Keep shell scripts and Git hooks normalized to LF line endings.\n"
)

OWNED_HOOK_VERSION_MARKER = "# repo-hook-version:"
OWNED_HOOK_VERSION = "8"
ADOPTED_SUFFIX = ".adopted"
LEGACY_ADOPTED_SUFFIXES = (".dfsadopted",)

GATE_VERSION_MARKER = "# repo-gate-version:"
GATE_VERSION = "4"

OVERLAY_HOOK_VERSION_MARKER = "# dfs-overlay-hook-version:"
OVERLAY_HOOK_VERSION = "1"
OVERLAY_HOOK_DIR = pathlib.Path(".git") / "dfs-hooks"
UPSTREAM_HOOKS_REL = pathlib.Path(".dfs") / "upstream-hooks.json"

HOOKS_PATH_BACKUP_KEY = "dfs.hooksPathBackup"
