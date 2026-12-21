"""Conservative input probes for opting into local Go suite reuse."""
from __future__ import annotations

import os
from pathlib import Path
import shutil
import subprocess
import time
import json

from .common.gitops import run_git_bytes

_GO_ENV_KEYS = (
    "GOROOT", "GOTOOLDIR", "GOVERSION", "GOOS", "GOARCH", "GOFLAGS",
    "GOEXPERIMENT", "GOWORK", "CGO_ENABLED", "CC", "CXX", "GOENV",
    "GOMODCACHE",
)


def full_go_command(argv: list[str]) -> bool:
    return argv[1:] in (["test", "./..."], ["test", "-count=1", "./..."])


def fresh_go_invocations(invocations: list[tuple[list[str], str]]) -> list[tuple[list[str], str]]:
    return [([*argv[:-1], "-v", *([] if "-count=1" in argv else ["-count=1"]), argv[-1]], label)
            for argv, label in invocations]


def _json_probe(args: list[str], directory: Path, end: float) -> dict | None:
    remaining = end - time.monotonic()
    if remaining <= 0:
        return None
    try:
        result = subprocess.run(
            args, cwd=directory, env=dict(os.environ, GOPROXY="off", GOSUMDB="off"),
            stdin=subprocess.DEVNULL, capture_output=True, check=False, timeout=remaining,
        )
        if result.returncode or len(result.stdout) > 128 * 1024:
            return None
        data = json.loads(result.stdout)
    except (OSError, ValueError, subprocess.TimeoutExpired):
        return None
    return data if isinstance(data, dict) else None


def _local_manifests(root: Path, directory: Path, data: dict) -> list[str] | None:
    """Outside-tree local module replacements cannot be keyed by the Git tree."""
    paths = [directory / "go.mod"]
    for replace in data.get("Replace") or []:
        new = replace["New"]
        if not new.get("Version"):
            paths.append(directory / new["Path"] / "go.mod")
    sums = [path.with_name("go.sum") for path in paths]
    paths.extend(path for path in sums if path.exists() or path.is_symlink())
    if any(path.is_symlink() or not path.is_file() for path in paths):
        return None
    return [path.resolve().relative_to(root).as_posix() for path in paths]


def _git_visible(root: Path, names: set[str]) -> bool:
    result = run_git_bytes(
        root, "--literal-pathspecs", "ls-files", "-z", "--cached", "--others",
        "--exclude-standard", "--", *sorted(names),
    )
    return not result.returncode and set(result.stdout.split(b"\0")[:-1]) == {
        os.fsencode(name) for name in names
    }


def _file_identity(path: Path) -> list[object]:
    path = path.resolve(strict=True)
    stat = path.stat()
    return [os.fspath(path), stat.st_size, stat.st_mtime_ns, stat.st_ctime_ns]


def probe_go_inputs(root: Path, invocations: list[tuple[list[str], str]], deadline: float | None) -> list | None:
    """Probe the selected toolchain/module inputs, or decline to reuse on uncertainty."""
    end = min(deadline if deadline is not None else float("inf"), time.monotonic() + 3)
    executable = shutil.which(invocations[0][0][0])
    if not executable:
        return None
    root = root.resolve()
    try:
        probes, names = _module_probes(root, executable, invocations, end)
        if not probes or not _git_visible(root, names):
            return None
        return [_file_identity(Path(executable)), probes]
    except (OSError, ValueError, KeyError, TypeError):
        return None


def _module_probes(root: Path, executable: str, invocations: list, end: float) -> tuple[list, set[str]]:
    probes: list = []
    names: set[str] = set()
    for _, label in invocations:
        directory = root / label
        env = _json_probe([executable, "env", "-json", *_GO_ENV_KEYS], directory, end)
        if not env or not all(key in env for key in _GO_ENV_KEYS):
            return [], set()
        if env["GOFLAGS"] or env["GOWORK"] not in ("", "off"):
            return [], set()
        module = _json_probe([executable, "mod", "edit", "-json"], directory, end)
        manifests = _local_manifests(root, directory, module) if module else None
        if not manifests:
            return [], set()
        names.update(manifests)
        suffix = ".exe" if os.name == "nt" else ""
        compiler = _file_identity(Path(env["GOTOOLDIR"]) / ("compile" + suffix))
        probes.append([label, env, compiler])
    return probes, names
