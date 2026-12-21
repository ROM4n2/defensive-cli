"""Cheap, conservative admission for test suites with no root manifest."""
from __future__ import annotations

from dataclasses import dataclass
import os
from pathlib import Path

from .common.gitops import run_git_bytes
from .subprojects import eligible

_MAX_ROOT_ENTRIES = 256
_LOCAL_NAMES = frozenset({
    ".git", ".venv", ".pytest_cache", "__pycache__", ".dfs", ".pi", ".codex", ".claude",
})
_METADATA = frozenset({".dfs.toml", ".gitignore", ".gitattributes", ".editorconfig", "license", "copying"})
_CONFIGURE = "set [tests].command in .dfs.toml for the intended suite(s)."


@dataclass(frozen=True)
class FlatPytestEntry:
    found: bool = False
    reason: str = "no root test manifest or supported flat pytest suite."
    suggest_discovery: bool = False

    @property
    def next_action(self) -> str:
        if self.found:
            return "run `dfs-cli run` to verify the whole pytest suite."
        if self.suggest_discovery:
            return "use --discover if this repo has nested test projects, or " + _CONFIGURE
        return _CONFIGURE


def _root_names(root: Path) -> tuple[list[str], FlatPytestEntry | None]:
    files: list[str] = []
    with os.scandir(root) as entries:
        for index, entry in enumerate(entries, start=1):
            if index > _MAX_ROOT_ENTRIES:
                return [], FlatPytestEntry(reason="root test entry inspection exceeded its limit.")
            name = entry.name.lower()
            if name in _LOCAL_NAMES:
                continue
            if entry.is_dir(follow_symlinks=False):
                return [], FlatPytestEntry(
                    reason="non-flat repository without a root test manifest.", suggest_discovery=True
                )
            if not entry.is_file(follow_symlinks=False):
                return [], FlatPytestEntry(reason="root contains a link or special entry; test scope is unknown.")
            if name.endswith(".py"):
                files.append(entry.name)
            elif name not in _METADATA and not name.endswith((".md", ".rst")):
                return [], FlatPytestEntry(reason="unrecognized root files; test scope is unknown.")
    return files, None


def flat_pytest_entry(root: Path) -> FlatPytestEntry:
    """Recognize flat pytest layouts without recursion, dependency probing or collection."""
    try:
        files, block = _root_names(root)
        if block:
            return block
        if not any(name.startswith("test_") or name.endswith("_test.py") for name in files):
            return FlatPytestEntry()
        if os.environ.get("PYTEST_ADDOPTS", "").strip():
            return FlatPytestEntry(reason="PYTEST_ADDOPTS can narrow the default pytest suite.")
        # Git decides which files are ignored; tracked paths are not treated as ignored.
        result = run_git_bytes(
            root, "--literal-pathspecs", "ls-files", "-z", "--cached", "--others", "--exclude-standard",
            "--", *sorted(files),
        )
    except OSError:
        return FlatPytestEntry(reason="could not inspect the flat pytest suite.")
    if result.returncode or set(result.stdout.split(b"\0")[:-1]) != {os.fsencode(name) for name in files}:
        return FlatPytestEntry(reason="ignored Python files or unknown Git scope prevent flat pytest inference.")
    return FlatPytestEntry(found=True)


def flat_pytest_command(command: tuple[str, ...]) -> tuple[str, ...]:
    """Keep default discovery at the root without inherited path/addopts defaults."""
    return (
        *command, "-o", "addopts=", "-o", "testpaths=", "-o", "norecursedirs=*",
        "--confcutdir=.", "-p", "no:cacheprovider",
    )


def is_scoped_go_entry(root: Path, label: str, module: Path) -> bool:
    """A targeted submodule does not need a recursive repository scan."""
    relative = module.relative_to(root.resolve())
    return (
        bool(relative.parts) and eligible(relative.parts)
        and not (module / "go.mod").is_symlink()
        and (root / label.removesuffix("/...")).is_dir()
    )
