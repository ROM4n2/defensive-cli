"""`dfs-cli run [target]` — the one command an agent must remember.

Two hard rules keep this honest:

* the test engine is locked to an array template (``shell=False``), so a "target" can only
  ever be a path, never a command;
* a green exit code with zero executed test cases is a failure, because that is precisely
  how an agent accidentally ships a fake green.
"""
from __future__ import annotations

import datetime
from dataclasses import replace
import os
import pathlib
import re
import subprocess
import sys
import threading
import time
from typing import IO

from .common import gitops
from .config import Config, ConfigError, engine_for, load_config
from .state import acceptance_key, record_pass
from .subprojects import eligible, has_root_marker

TAIL_LINES = 40
PROGRESS_INTERVAL_S = 10.0
_PROGRESS_LABEL_MAX = 80
_FORBIDDEN_TARGET_CHARS = frozenset(";|&$><`\n\r\t")
_GO_MODULE_IGNORE_DIRS = frozenset({
    ".git", ".venv", "venv", "node_modules", "vendor", "testdata", "__pycache__", ".pytest_cache",
})


class RunError(Exception):
    """The run could not be set up; carries the exact next action for the agent."""

    def __init__(self, message: str, hint: str) -> None:
        super().__init__(message)
        self.message = message
        self.hint = hint


def _now() -> str:
    return datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds")


def _check_target_syntax(target: str) -> None:
    hint = "[NEXT] pass a path that exists in the repo, e.g. `dfs-cli run tests/test_api.py`."
    if not target or target.startswith("-"):
        raise RunError(f"invalid target {target!r}: expected a test file, directory, or package path", hint)
    if any(char in _FORBIDDEN_TARGET_CHARS for char in target):
        raise RunError(
            f"refusing target {target!r}: shell metacharacters are not allowed; pass a plain path", hint
        )


def _resolve_repo_target(
    root: pathlib.Path, target: str, fs_part: str, base: pathlib.Path | None = None
) -> tuple[pathlib.Path, pathlib.PurePosixPath]:
    hint = "[NEXT] pass a path that exists in the repo, e.g. `dfs-cli run tests/test_api.py`."
    root_resolved = root.resolve()
    anchor = (base or root_resolved).resolve()
    try:
        candidate = (anchor / fs_part).resolve()
        rel = candidate.relative_to(root_resolved)
    except ValueError as exc:
        raise RunError(f"refusing target {target!r}: outside the repository root", hint) from exc
    except OSError as exc:
        raise RunError(f"target {target!r} is not a valid path relative to {anchor}", hint) from exc
    if not candidate.exists():
        raise RunError(f"target {target!r} does not exist relative to {anchor}", hint)
    return candidate, pathlib.PurePosixPath(rel.as_posix())


def validate_target(root: pathlib.Path, target: str, base: pathlib.Path | None = None) -> str:
    """Accept only an existing path inside the repository; reject anything that looks like a command."""
    _check_target_syntax(target)
    _candidate, rel = _resolve_repo_target(root, target, target, base)
    return rel.as_posix()


def _nearest_go_module(root: pathlib.Path, start: pathlib.Path) -> pathlib.Path | None:
    """Return the closest ancestor of `start` (within `root`) that contains `go.mod`."""
    current = start if start.is_dir() else start.parent
    while True:
        if (current / "go.mod").is_file():
            return current
        if current == root or current.parent == current:
            return None
        current = current.parent


def _go_plan_target(
    root: pathlib.Path, target: str, base: pathlib.Path | None = None
) -> tuple[str, str, pathlib.Path]:
    """Return `(repo_label, module_arg, module_dir)` for a Go target.

    `repo_label` is always relative to the git root (used for display and receipt scope);
    `module_arg` is relative to the nearest Go module root that contains the target.
    """
    _check_target_syntax(target)
    raw = target.replace("\\", "/")
    raw_stripped = raw.rstrip("/") or "/"
    if raw_stripped in ("...", "./..."):
        is_recursive = True
        fs_part = "."
    elif raw_stripped.endswith("/..."):
        is_recursive = True
        fs_part = raw_stripped[:-4] or "/"
    else:
        is_recursive = False
        fs_part = raw_stripped

    root_resolved = root.resolve()
    candidate, rel = _resolve_repo_target(root, target, fs_part, base)
    if is_recursive and not candidate.is_dir():
        raise RunError(
            f"target {target!r} is not a directory",
            "[NEXT] pass a directory with `/...`, e.g. `dfs-cli run internal/memory/...`.",
        )
    package_dir = candidate
    if not is_recursive and candidate.is_file() and candidate.suffix == ".go":
        package_dir = candidate.parent
        rel = pathlib.PurePosixPath(package_dir.relative_to(root_resolved).as_posix())

    rel_posix = rel.as_posix()
    if rel_posix == ".":
        repo_label = "./..." if is_recursive else "."
    else:
        repo_label = f"./{rel_posix}/..." if is_recursive else f"./{rel_posix}"

    module_dir = _nearest_go_module(root_resolved, package_dir)
    if module_dir is None:
        return repo_label, repo_label, root_resolved

    rel_module = package_dir.relative_to(module_dir).as_posix()
    if rel_module == ".":
        module_arg = "./..." if is_recursive else "."
    else:
        module_arg = f"./{rel_module}/..." if is_recursive else f"./{rel_module}"
    return repo_label, module_arg, module_dir


def _with_go_dir(argv: list[str], module_dir: pathlib.Path, root: pathlib.Path) -> list[str]:
    """Insert `-C <moduleRel>` after the `go` executable when running outside the root module."""
    root_resolved = root.resolve()
    module_resolved = module_dir.resolve()
    if module_resolved == root_resolved:
        return list(argv)
    rel = module_resolved.relative_to(root_resolved).as_posix()
    return [argv[0], "-C", rel, *argv[1:]]


def _go_module_dirs(root: pathlib.Path) -> list[pathlib.Path]:
    """Discover Go module roots: the repo root first (if it has `go.mod`), then nested modules."""
    if not (root / "go.mod").is_file():
        return []
    modules = [root]
    for dirpath, dirnames, filenames in os.walk(root):
        dirnames[:] = sorted(
            name for name in dirnames if name not in _GO_MODULE_IGNORE_DIRS and not name.startswith(".")
        )
        current = pathlib.Path(dirpath)
        if current != root and "go.mod" in filenames:
            modules.append(current)
    return [modules[0], *sorted(modules[1:], key=lambda path: path.relative_to(root).as_posix())]


def _go_test_argv(command: tuple[str, ...], normalized_target: str) -> list[str]:
    """Replace `./...` in a Go test command with `normalized_target`, or append if absent."""
    replaced = False
    argv: list[str] = []
    for token in command:
        if token == "./...":
            argv.append(normalized_target)
            replaced = True
        else:
            argv.append(token)
    if not replaced:
        argv.append(normalized_target)
    return argv


def _changed_test_targets(root: pathlib.Path, cfg: Config) -> list[str]:
    """Derive a fast layer from the diff: changed test files only, for pytest-style engines."""
    if cfg.engine != "pytest":
        return []
    entries = gitops.status_entries(root) or []
    targets: list[str] = []
    for _code, rel in entries:
        name = pathlib.PurePosixPath(rel).name
        if name.startswith("test_") or name.endswith("_test.py") or rel.startswith(("tests/", "test/")):
            if rel.endswith(".py") and (root / rel).is_file():
                targets.append(rel)
    return sorted(dict.fromkeys(targets))[:5]


def _plan(
    cfg: Config, root: pathlib.Path, target: str | None, *, base: pathlib.Path | None = None
) -> tuple[list[str], str, bool]:
    """Choose the argv template, its human-readable label, and whether it records a full-suite receipt."""
    if target:
        if cfg.engine == "go":
            label, module_arg, module_dir = _go_plan_target(root, target, base)
            argv = _go_test_argv(cfg.test_command, module_arg)
            return _with_go_dir(argv, module_dir, root), label, label == "./..."
        label = validate_target(root, target, base)
        return [*cfg.test_command, label], label, False
    if cfg.fast_command:
        return list(cfg.fast_command), "fast", True
    derived = _changed_test_targets(root, cfg)
    if derived:
        return [*cfg.test_command, *derived], " ".join(derived), True
    return list(cfg.test_command), "all", True


def _go_suite_invocations(
    cfg: Config, root: pathlib.Path, argv: list[str], target: str | None
) -> list[tuple[list[str], str]]:
    """Expand a bare Go suite run across nested modules; single `(argv, '')` otherwise."""
    if target is not None or cfg.fast_command or cfg.engine != "go":
        return [(argv, "")]
    modules = _go_module_dirs(root)
    if len(modules) <= 1:
        return [(argv, "")]
    invocations: list[tuple[list[str], str]] = []
    for module in modules:
        label = "" if module == root else module.relative_to(root).as_posix()
        invocations.append((_with_go_dir(argv, module, root), label))
    return invocations


def _rootless_go(
    cfg: Config, root: pathlib.Path, target: str | None, base: pathlib.Path | None,
) -> Config:
    """Keep ordinary runs off the discovery path; a scoped Go target needs only its ancestors."""
    if cfg.test_command_explicit or cfg.fast_command or has_root_marker(root):
        return cfg
    if target is None:
        raise RunError(
            "no root test manifest or configured test command.",
            "[NEXT] run `dfs-cli run --discover` to inspect subprojects, then set [tests].command in .dfs.toml.",
        )
    try:
        label, _, module = _go_plan_target(root, target, base)
    except RunError:
        return cfg  # The original target validator reports the error.
    if module == root.resolve() or not eligible(module.relative_to(root.resolve()).parts):
        return cfg
    if (module / "go.mod").is_symlink() or not (root / label.removesuffix("/...")).is_dir():
        return cfg
    return replace(cfg, test_command=("go", "test", "./..."))


def _spawn_env(argv: list[str], root: pathlib.Path) -> dict[str, str] | None:
    """Include `src/` on PYTHONPATH for pytest runs in src-layout repositories."""
    if engine_for(argv) != "pytest":
        return None
    src = root / "src"
    if not src.is_dir():
        return None
    src_dir = os.path.realpath(src)
    src_norm = os.path.normcase(src_dir)
    existing = os.environ.get("PYTHONPATH", "")
    for entry in existing.split(os.pathsep):
        if not entry:
            continue
        resolved_entry = os.path.realpath(entry if os.path.isabs(entry) else root / entry)
        if os.path.normcase(resolved_entry) == src_norm:
            return None
    env = dict(os.environ)
    env["PYTHONPATH"] = f"{existing}{os.pathsep}{src_dir}" if existing else src_dir
    return env


def _progress_label(argv: list[str]) -> str:
    """Collapse an argv into one bounded line suitable for a periodic heartbeat."""
    text = " ".join(" ".join(argv).split())
    if len(text) > _PROGRESS_LABEL_MAX:
        text = text[: _PROGRESS_LABEL_MAX - 3].rstrip() + "..."
    return text


def _emit_progress(argv: list[str], elapsed_s: float) -> None:
    """Announce that a long-running engine is still alive, without touching stdout."""
    print(
        f"[RUN] {_progress_label(argv)} still running (elapsed {elapsed_s:.1f}s)",
        file=sys.stderr,
        flush=True,
    )


def _pump_stream(stream: IO[str], sink: list[str]) -> None:
    """Drain a child pipe concurrently so neither stream can fill up and block the engine."""
    try:
        for chunk in iter(stream.readline, ""):
            sink.append(chunk)
    finally:
        stream.close()


def _spawn(argv: list[str], root: pathlib.Path) -> subprocess.CompletedProcess[str]:
    try:
        proc = subprocess.Popen(
            argv,
            cwd=str(root),
            env=_spawn_env(argv, root),
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            encoding="utf-8",
            errors="replace",
        )
    except FileNotFoundError as exc:
        raise RunError(
            f"test engine '{argv[0]}' is not on PATH",
            "[NEXT] install it, or fix the configured command in .dfs.toml.",
        ) from exc
    except OSError as exc:
        raise RunError(
            f"could not start the test engine — {exc}",
            "[NEXT] fix the configured command in .dfs.toml and re-run.",
        ) from exc

    stdout_parts: list[str] = []
    stderr_parts: list[str] = []
    assert proc.stdout is not None and proc.stderr is not None
    readers = (
        threading.Thread(target=_pump_stream, args=(proc.stdout, stdout_parts), daemon=True),
        threading.Thread(target=_pump_stream, args=(proc.stderr, stderr_parts), daemon=True),
    )
    for reader in readers:
        reader.start()

    started = time.monotonic()
    next_tick = PROGRESS_INTERVAL_S
    try:
        while True:
            elapsed = time.monotonic() - started
            remaining = next_tick - elapsed
            if remaining > 0:
                try:
                    proc.wait(timeout=remaining)
                    break
                except subprocess.TimeoutExpired:
                    continue
            if proc.poll() is not None:
                break
            _emit_progress(argv, elapsed)
            next_tick = elapsed + PROGRESS_INTERVAL_S
    except BaseException:
        proc.kill()
        proc.wait()
        raise
    finally:
        for reader in readers:
            reader.join()
    return subprocess.CompletedProcess(
        argv, proc.returncode, "".join(stdout_parts), "".join(stderr_parts)
    )


def _spawn_all(
    invocations: list[tuple[list[str], str]], root: pathlib.Path
) -> tuple[subprocess.CompletedProcess[str], list[str]]:
    """Run every planned invocation in order and aggregate outputs for verification."""
    if len(invocations) == 1:
        argv, _label = invocations[0]
        return _spawn(argv, root), []
    results: list[tuple[str, subprocess.CompletedProcess[str]]] = [
        (label, _spawn(argv, root)) for argv, label in invocations
    ]
    failed = [label or "." for label, proc in results if proc.returncode != 0]
    # Passing modules first, failing modules last: the printed tail always surfaces the failure.
    ordered = [item for item in results if item[1].returncode == 0] + [
        item for item in results if item[1].returncode != 0
    ]
    stdout_parts: list[str] = []
    stderr_parts: list[str] = []
    for label, proc in ordered:
        header = f"== go module {label or '.'} =="
        stdout_parts.append(f"{header}\n{proc.stdout or ''}")
        if proc.stderr:
            stderr_parts.append(f"{header}\n{proc.stderr}")
    code = next(proc.returncode for _label, proc in results if proc.returncode != 0) if failed else 0
    combined = subprocess.CompletedProcess(
        list(invocations[0][0]), code, "".join(stdout_parts), "".join(stderr_parts)
    )
    return combined, failed


def _empty_run_reason(engine: str, output: str) -> str | None:
    """Return a reason when the engine ran zero test cases, else None."""
    if engine == "pytest":
        if "no tests ran" in output:
            return "pytest collected nothing"
        passed = re.search(r"(\d+) passed", output)
        if passed and int(passed.group(1)) == 0:
            return "pytest reported 0 passed"
        if not passed and re.search(r"(\d+) (?:skipped|deselected|xfailed)", output):
            return "every collected test was skipped/deselected"
        return None
    lines = output.splitlines()
    ok_lines = [ln for ln in lines if ln.startswith("ok ")]
    if engine == "go":
        if any(ln.startswith("FAIL") for ln in lines):
            return None
        if not ok_lines and "[no test files]" in output:
            return "go test found no test files"
        return None
    if engine == "node":
        if "no test specified" in output or re.search(r"^0 passing", output, re.M):
            return "node test runner reported 0 passing"
        return None
    for marker in ("no tests ran", "[no test files]", "0 passing", "Ran 0 tests"):
        if marker == "[no test files]" and ok_lines:
            continue
        if marker in output:
            return f"engine reported {marker!r}"
    return None


def _print_tail(text: str) -> None:
    lines = text.rstrip().splitlines()
    if not lines:
        return
    if len(lines) > TAIL_LINES:
        print(f"... ({len(lines) - TAIL_LINES} earlier line(s) omitted)")
        lines = lines[-TAIL_LINES:]
    for line in lines:
        print(line)


def _verify_and_record(root: pathlib.Path, proc: subprocess.CompletedProcess[str],
                       argv: list[str], label: str, initial_tree: str,
                       *, acceptance: bool, engine: str, record_receipt: bool = True,
                       failed_modules: list[str] | None = None) -> int:
    """Turn the engine result into a receipt or a two-line block."""
    invocation = "dfs-cli run" + ("" if label == "all" else f" {label}")
    combined = (proc.stdout or "") + (proc.stderr or "")
    _print_tail(combined)

    # Zero-case detection comes first: "no tests ran" is a different problem from "tests failed",
    # and pytest/unittest report it with a non-zero code that would otherwise mask the real cause.
    reason = _empty_run_reason(engine, combined)
    if reason:
        print(f"[BLOCK] run: zero test cases executed — {reason}.", file=sys.stderr)
        hint = "configure a command that runs real checks" if acceptance else "point the target at real tests"
        print(f"[NEXT] {hint}; an empty run is not a pass.", file=sys.stderr)
        return 1

    if proc.returncode != 0:
        if failed_modules:
            cause = f"go test failed in module(s): {', '.join(failed_modules)} (exit {proc.returncode})."
        else:
            cause = f"`{' '.join(argv)}` exited {proc.returncode}."
        print(f"[BLOCK] run: {cause}", file=sys.stderr)
        print(f"[NEXT] fix the failure above, then re-run `{invocation}`.", file=sys.stderr)
        return 1

    final_tree = _snapshot(root)
    if final_tree != initial_tree:
        raise RunError(
            "worktree changed while tests were running; no new receipt was issued.",
            f"[NEXT] stop concurrent edits or tracked output writes, then re-run `{invocation}`.",
        )
    scope = "acceptance" if acceptance else label
    if not record_receipt:
        print(f"targeted pass (no stop-gate receipt): {scope} @ tree {initial_tree[:10]}")
        print(
            "[NEXT] run bare `dfs-cli run` (without a target path) before ending the turn"
            " to record the stop-gate receipt."
        )
        return 0
    accepted = acceptance_key(initial_tree, argv) if acceptance else ""
    record_pass(root, initial_tree, scope, _now(), accepted=accepted)
    prefix = "verified (repository)" if acceptance else "verified"
    print(f"{prefix}: {scope} @ tree {initial_tree[:10]}")
    return 0


def _snapshot(root: pathlib.Path) -> str:
    tree_hash = gitops.worktree_tree_hash(root)
    if not tree_hash:
        raise RunError(
            "cannot compute the worktree tree hash.",
            "[NEXT] check that `git add -A` / `git write-tree` work in this repo.",
        )
    return tree_hash


def _plan_acceptance(cfg: Config, target: str | None) -> tuple[list[str], str, bool]:
    if target is not None:
        raise RunError("--acceptance cannot be combined with a target.",
                       "[NEXT] run `dfs-cli run --acceptance` without a path.")
    if not cfg.acceptance_command:
        raise RunError("no repository acceptance command is configured.",
                       "[NEXT] configure `[tests] acceptance_command` in .dfs.toml.")
    return list(cfg.acceptance_command), "--acceptance", True


def run(
    root: pathlib.Path, target: str | None = None, *, acceptance: bool = False,
    base: pathlib.Path | None = None,
) -> int:
    """Execute the locked test template and issue a tree-hash receipt on success."""
    try:
        cfg = load_config(root)
    except ConfigError as exc:
        print(f"[BLOCK] run: cannot load .dfs.toml — {exc}", file=sys.stderr)
        print("[NEXT] fix .dfs.toml so it parses, then re-run `dfs-cli run`.", file=sys.stderr)
        return 1

    try:
        if acceptance:
            argv, label, record_receipt = _plan_acceptance(cfg, target)
            invocations = [(argv, "")]
        else:
            cfg = _rootless_go(cfg, root, target, base)
            argv, label, record_receipt = _plan(cfg, root, target, base=base)
            invocations = _go_suite_invocations(cfg, root, argv, target)
        initial_tree = _snapshot(root)
        proc, failed_modules = _spawn_all(invocations, root)
        engine = engine_for(argv) if acceptance else cfg.engine
        return _verify_and_record(
            root, proc, argv, label, initial_tree,
            acceptance=acceptance, engine=engine, record_receipt=record_receipt,
            failed_modules=failed_modules,
        )
    except RunError as exc:
        print(f"[BLOCK] run: {exc.message}", file=sys.stderr)
        print(exc.hint, file=sys.stderr)
        return 1
