"""Bounded manifest discovery for repositories without a root test engine."""
from __future__ import annotations

import os
from pathlib import Path

_MANIFESTS = {
    "go.mod": "go", "package.json": "node", "pyproject.toml": "python",
    "setup.py": "python", "setup.cfg": "python", "pytest.ini": "python", "tox.ini": "python",
}
_IGNORED = frozenset({
    "node_modules", "vendor", "venv", "env", "__pycache__", "dist", "build",
    "testdata", "fixtures", "__fixtures__", "tests", "test",
})
_MAX_DEPTH = 6
_MAX_DIRS = 2048


class DiscoveryError(Exception):
    """A partial scan cannot justify a full-suite receipt."""


def eligible(parts: tuple[str, ...]) -> bool:
    return all(not part.startswith(".") and part.lower() not in _IGNORED for part in parts)


def has_root_marker(root: Path) -> bool:
    return any((root / name).exists() for name in (*_MANIFESTS, "tests", "test"))


def _eligible_children(current: Path, names: list[str]) -> list[str]:
    result = []
    for name in sorted(names):
        child = current / name
        if eligible((name,)) and not child.is_symlink() and child.resolve() == child:
            result.append(name)
    return result


def discover(root: Path) -> list[tuple[Path, str]]:
    """Return sorted eligible nested manifests; never trust an incomplete scan."""
    root = root.resolve()
    candidates = set()

    def raise_walk_error(error: OSError) -> None:
        raise DiscoveryError(f"cannot inspect subprojects: {error}.")

    for count, (dirname, children, files) in enumerate(os.walk(root, onerror=raise_walk_error), start=1):
        current = Path(dirname)
        if count > _MAX_DIRS:
            raise DiscoveryError(f"subproject discovery exceeded {_MAX_DIRS} directories.")
        try:
            children[:] = _eligible_children(current, children)
        except (OSError, RuntimeError) as exc:
            raise DiscoveryError(f"cannot inspect subprojects: {exc}.") from exc
        if len(current.relative_to(root).parts) >= _MAX_DEPTH and children:
            raise DiscoveryError(f"subproject discovery exceeded depth {_MAX_DEPTH}.")
        if current != root:
            for name in _MANIFESTS.keys() & set(files):
                manifest = current / name
                if not manifest.is_symlink() and manifest.is_file():
                    candidates.add((current, _MANIFESTS[name]))
    return sorted(candidates, key=lambda entry: (entry[0].relative_to(root).as_posix(), entry[1]))
