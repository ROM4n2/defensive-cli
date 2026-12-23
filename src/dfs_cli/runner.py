"""`dfs-cli run [target]` — the one command an agent must remember.

Two hard rules keep this honest:

* the test engine is locked to an array template (``shell=False``), so a "target" can only
  ever be a path, never a command;
* a green exit code with zero executed test cases is a failure, because that is precisely
  how an agent accidentally ships a fake green.
"""
from __future__ import annotations

import codecs
import datetime
from dataclasses import dataclass, replace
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
from .go_reuse import fresh_go_invocations, full_go_command
from .run_reuse import LastPass, runner_inputs
from .run_progress import clear_progress, prepare_resume_progress, save_progress
from .state import acceptance_key, invalidate_pass, load_state, record_pass
from .subprojects import has_root_marker
from .test_entry import flat_pytest_command, flat_pytest_entry, is_scoped_go_entry

TAIL_LINES = 40
PROGRESS_INTERVAL_S = 10.0
_PROGRESS_LABEL_MAX = 80
_PROGRESS_EXCERPT_MAX = 80
_PIPE_CHUNK_BYTES = 4096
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


class _SoftTimeout(Exception):
    """The configured soft timeout budget expired; carries the killed child's partial output."""

    def __init__(self, proc: subprocess.CompletedProcess[str]) -> None:
        super().__init__("soft timeout")
        self.proc = proc


class _DiscoveryFailed(Exception):
    """Shard discovery (pytest collection / go list) exited non-zero."""

    def __init__(self, proc: subprocess.CompletedProcess[str], argv: list[str]) -> None:
        super().__init__("test discovery failed")
        self.proc = proc
        self.argv = argv


@dataclass(frozen=True)
class _Shard:
    """One resumable unit of work: a pytest test file or a Go package."""

    shard_id: str
    argv: list[str]
    header: str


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
    cfg: Config, root: pathlib.Path, target: str | None, *, base: pathlib.Path | None = None,
    full: bool = False,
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
    derived = [] if full else _changed_test_targets(root, cfg)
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


def _resolve_entry(
    cfg: Config, root: pathlib.Path, target: str | None, base: pathlib.Path | None,
) -> tuple[Config, bool]:
    if cfg.test_command_explicit or cfg.fast_command or has_root_marker(root):
        return cfg, False
    if target is not None:
        try:
            label, _, module = _go_plan_target(root, target, base)
        except RunError:
            return cfg, False  # The original target validator reports the error.
        if is_scoped_go_entry(root, label, module):
            return replace(cfg, test_command=("go", "test", "./...")), False
        return cfg, False  # A target cannot issue the flat pytest full-suite receipt.
    entry = flat_pytest_entry(root)
    if not entry.found:
        raise RunError(entry.reason, "[NEXT] " + entry.next_action)
    return replace(cfg, test_command=flat_pytest_command(cfg.test_command)), True


def _spawn_env(argv: list[str], root: pathlib.Path) -> dict[str, str] | None:
    """Include `src/` on PYTHONPATH for pytest runs in src-layout repositories."""
    if engine_for(argv) != "pytest":
        return None
    env = dict(os.environ, PYTHONDONTWRITEBYTECODE="1")
    src = root / "src"
    if not src.is_dir():
        return env
    src_dir = os.path.realpath(src)
    src_norm = os.path.normcase(src_dir)
    existing = os.environ.get("PYTHONPATH", "")
    for entry in existing.split(os.pathsep):
        if not entry:
            continue
        resolved_entry = os.path.realpath(entry if os.path.isabs(entry) else root / entry)
        if os.path.normcase(resolved_entry) == src_norm:
            return env
    env["PYTHONPATH"] = f"{existing}{os.pathsep}{src_dir}" if existing else src_dir
    return env


def _progress_label(argv: list[str]) -> str:
    """Collapse an argv into one bounded line suitable for a periodic heartbeat."""
    text = " ".join(" ".join(argv).split())
    if len(text) > _PROGRESS_LABEL_MAX:
        text = text[: _PROGRESS_LABEL_MAX - 3].rstrip() + "..."
    return text


def _progress_excerpt(text: str) -> str:
    """Collapse recent engine output into a bounded single-line heartbeat excerpt."""
    collapsed = " ".join(text.split())
    if len(collapsed) > _PROGRESS_EXCERPT_MAX:
        collapsed = collapsed[: _PROGRESS_EXCERPT_MAX - 3].rstrip() + "..."
    return collapsed


class _OutputTracker:
    """Thread-safe last-output snapshot so a stalled engine stays diagnosable."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self._last_line = ""
        self._partial = ""
        self._last_at: float | None = None

    def record(self, text: str) -> None:
        with self._lock:
            self._last_at = time.monotonic()
            self._partial += text
            lines = self._partial.splitlines(keepends=True)
            if lines and not lines[-1].endswith(("\n", "\r")):
                self._partial = lines.pop()
            else:
                self._partial = ""
            for line in reversed(lines):
                collapsed = " ".join(line.split())
                if collapsed:
                    self._last_line = collapsed
                    break

    def snapshot(self) -> tuple[str, float | None]:
        with self._lock:
            current = " ".join(self._partial.split()) or self._last_line
            return current, self._last_at


def _emit_progress(
    argv: list[str],
    elapsed_s: float,
    *,
    last_output: str = "",
    idle_s: float | None = None,
) -> None:
    """Announce progress with recent engine output so a stalled run is diagnosable."""
    details = f"elapsed {elapsed_s:.1f}s"
    excerpt = _progress_excerpt(last_output)
    if excerpt:
        idle = idle_s if idle_s is not None else 0.0
        details += f', last output {idle:.1f}s ago: "{excerpt}"'
    else:
        details += ", no output yet"
    print(
        f"[RUN] {_progress_label(argv)} still running ({details})",
        file=sys.stderr,
        flush=True,
    )


def _emit_tick(argv: list[str], elapsed: float, tracker: _OutputTracker) -> None:
    last_output, last_at = tracker.snapshot()
    idle_s = time.monotonic() - last_at if last_at is not None else None
    _emit_progress(argv, elapsed, last_output=last_output, idle_s=idle_s)


def _pump_stream(stream: IO[bytes], sink: list[str], tracker: _OutputTracker) -> None:
    """Drain a child pipe in chunks so partial output is visible without blocking the engine."""
    decoder = codecs.getincrementaldecoder("utf-8")("replace")
    try:
        while True:
            chunk = stream.read1(_PIPE_CHUNK_BYTES)
            if not chunk:
                break
            text = decoder.decode(chunk)
            if text:
                sink.append(text)
                tracker.record(text)
        tail = decoder.decode(b"", final=True)
        if tail:
            sink.append(tail)
            tracker.record(tail)
    finally:
        stream.close()


def _spawn_argv(argv: list[str], root: pathlib.Path, deadline: float | None) -> subprocess.CompletedProcess[str]:
    return _spawn(argv, root, deadline=deadline) if deadline is not None else _spawn(argv, root)


def _wait_with_progress(
    proc: subprocess.Popen[bytes],
    argv: list[str],
    tracker: _OutputTracker,
    deadline: float | None = None,
) -> bool:
    started = time.monotonic()
    next_tick_at = started + PROGRESS_INTERVAL_S
    try:
        while True:
            now = time.monotonic()
            wake_at = next_tick_at
            if deadline is not None and deadline < wake_at:
                wake_at = deadline
            remaining = wake_at - now
            if remaining > 0:
                try:
                    proc.wait(timeout=remaining)
                    return False
                except subprocess.TimeoutExpired:
                    continue
            if proc.poll() is not None:
                return False
            if deadline is not None and time.monotonic() >= deadline:
                proc.kill()
                proc.wait()
                return True
            _emit_tick(argv, now - started, tracker)
            next_tick_at = now + PROGRESS_INTERVAL_S
    except BaseException:
        proc.kill()
        proc.wait()
        raise


def _spawn(
    argv: list[str], root: pathlib.Path, *, deadline: float | None = None
) -> subprocess.CompletedProcess[str]:
    try:
        proc = subprocess.Popen(
            argv,
            cwd=str(root),
            env=_spawn_env(argv, root),
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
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
    tracker = _OutputTracker()
    assert proc.stdout is not None and proc.stderr is not None
    readers = (
        threading.Thread(
            target=_pump_stream, args=(proc.stdout, stdout_parts, tracker), daemon=True
        ),
        threading.Thread(
            target=_pump_stream, args=(proc.stderr, stderr_parts, tracker), daemon=True
        ),
    )
    for reader in readers:
        reader.start()
    timed_out = False
    try:
        timed_out = _wait_with_progress(proc, argv, tracker, deadline)
    finally:
        for reader in readers:
            reader.join()
    completed = subprocess.CompletedProcess(
        argv, proc.returncode, "".join(stdout_parts), "".join(stderr_parts)
    )
    if timed_out:
        raise _SoftTimeout(completed)
    return completed


def _spawn_all(
    invocations: list[tuple[list[str], str]],
    root: pathlib.Path,
    *,
    deadline: float | None = None,
) -> tuple[subprocess.CompletedProcess[str], list[str]]:
    """Run every planned invocation in order and aggregate outputs for verification."""
    if len(invocations) == 1:
        argv, _label = invocations[0]
        return _spawn_argv(argv, root, deadline), []
    results: list[tuple[str, subprocess.CompletedProcess[str]]] = [
        (label, _spawn_argv(argv, root, deadline)) for argv, label in invocations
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


_GO_TEST_LIST_TEMPLATE = "{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}"


def _shard_summary(items: list[str]) -> str:
    return ", ".join(items) if items else "none"


def _pytest_derived_shards(
    root: pathlib.Path, cfg: Config, argv: list[str], label: str
) -> list[_Shard] | None:
    """Shard the changed-test-file plan without running pytest collection again."""
    derived = _changed_test_targets(root, cfg)
    if not derived or argv != [*cfg.test_command, *derived] or label != " ".join(derived):
        return None
    base = list(cfg.test_command)
    return [_Shard(file, [*base, file], f"pytest shard {file}") for file in derived]


def _parse_pytest_nodeids(output: str, root: pathlib.Path) -> list[str]:
    shards: list[str] = []
    for line in output.splitlines():
        clean = re.sub(r"\x1b\[[0-9;]*m", "", line).strip()
        if "::" not in clean:
            continue
        raw_path = clean.split("::", 1)[0].strip()
        try:
            rel = validate_target(root, raw_path)
        except RunError as exc:
            raise RunError(
                f"cannot map collected pytest item {raw_path!r} to a repository path: {exc.message}",
                "[NEXT] keep pytest targets inside the repository or set `[tests].resume = false`.",
            ) from exc
        if rel not in shards:
            shards.append(rel)
    return shards


def _pytest_collect_argv(argv: list[str]) -> list[str]:
    """Collect nodeids with one quiet flag, regardless of the template's verbosity flags."""
    cleaned = [
        token for token in argv
        if not (
            token in ("--quiet", "--verbose")
            or (len(token) > 1 and set(token[1:]) <= {"q"})
            or (len(token) > 1 and set(token[1:]) <= {"v"})
        )
    ]
    return [*cleaned, "--collect-only", "-q"]


def _pytest_collect_shards(
    root: pathlib.Path, argv: list[str], deadline: float | None
) -> list[_Shard]:
    collect_argv = _pytest_collect_argv(argv)
    proc = _spawn_argv(collect_argv, root, deadline)
    if proc.returncode != 0:
        raise _DiscoveryFailed(proc, collect_argv)
    files = _parse_pytest_nodeids((proc.stdout or "") + (proc.stderr or ""), root)
    return [_Shard(file, [*argv, file], f"pytest shard {file}") for file in files]


def _go_package_shards(
    root: pathlib.Path, cfg: Config, deadline: float | None
) -> list[_Shard]:
    go_bin = cfg.test_command[0]
    shards: list[_Shard] = []
    seen: set[str] = set()
    for module in _go_module_dirs(root):
        list_argv = _with_go_dir(
            [go_bin, "list", "-f", _GO_TEST_LIST_TEMPLATE, "./..."], module, root
        )
        proc = _spawn_argv(list_argv, root, deadline)
        if proc.returncode != 0:
            raise _DiscoveryFailed(proc, list_argv)
        for line in (proc.stdout or "").splitlines():
            pkg = line.strip()
            if not pkg or pkg in seen:
                continue
            seen.add(pkg)
            test_argv = _with_go_dir(_go_test_argv(cfg.test_command, pkg), module, root)
            shards.append(_Shard(pkg, test_argv, f"go package {pkg}"))
    return shards


def _build_shards(
    root: pathlib.Path, cfg: Config, argv: list[str], label: str, deadline: float | None
) -> list[_Shard]:
    if cfg.engine == "go":
        return _go_package_shards(root, cfg, deadline)
    derived = _pytest_derived_shards(root, cfg, argv, label)
    if derived is not None:
        return derived
    return _pytest_collect_shards(root, argv, deadline)


def _combine_shard_results(
    results: list[tuple[_Shard, subprocess.CompletedProcess[str]]]
) -> subprocess.CompletedProcess[str]:
    ordered = [item for item in results if item[1].returncode == 0] + [
        item for item in results if item[1].returncode != 0
    ]
    stdout_parts: list[str] = []
    stderr_parts: list[str] = []
    for shard, proc in ordered:
        header = f"== {shard.header} =="
        stdout_parts.append(f"{header}\n{proc.stdout or ''}")
        if proc.stderr:
            stderr_parts.append(f"{header}\n{proc.stderr}")
    code = next((proc.returncode for _shard, proc in results if proc.returncode != 0), 0)
    return subprocess.CompletedProcess([], code, "".join(stdout_parts), "".join(stderr_parts))


def _positive_count(engine: str, output: str) -> int:
    """Return proven test passes for one shard: pytest passed count or Go ok package."""
    if engine == "pytest":
        match = re.search(r"(\d+) passed", output)
        count = int(match.group(1)) if match else 0
        return count if count > 0 else 0
    lines = output.splitlines()
    if engine == "go" and not any(line.startswith("FAIL") for line in lines):
        return 1 if any(line.startswith("ok ") for line in lines) else 0
    return 0


def _run_pending_shards(
    root: pathlib.Path,
    pending: list[_Shard],
    tree_hash: str,
    command: list[str],
    completed: list[str],
    evidence: dict[str, int],
    engine: str,
    total: int,
    deadline: float | None,
) -> tuple[list[tuple[_Shard, subprocess.CompletedProcess[str]]], bool]:
    results: list[tuple[_Shard, subprocess.CompletedProcess[str]]] = []
    timed_out = False
    for shard in pending:
        if deadline is not None and time.monotonic() >= deadline:
            timed_out = True
            break
        try:
            proc = _spawn_argv(shard.argv, root, deadline)
        except _SoftTimeout as exc:
            results.append((shard, exc.proc))
            timed_out = True
            break
        results.append((shard, proc))
        if proc.returncode == 0:
            count = _positive_count(engine, (proc.stdout or "") + (proc.stderr or ""))
            if count > 0:
                completed.append(shard.shard_id)
                evidence[shard.shard_id] = count
                save_progress(root, tree_hash, command, completed, evidence)
                print(
                    f"[RUN] shard passed: {shard.shard_id} ({len(completed)}/{total})",
                    file=sys.stderr,
                    flush=True,
                )
    return results, timed_out


def _report_shard_timeout(
    cfg: Config,
    results: list[tuple[_Shard, subprocess.CompletedProcess[str]]],
    shards: list[_Shard],
    completed: list[str],
) -> int:
    if results:
        combined = _combine_shard_results(results)
        _print_tail((combined.stdout or "") + (combined.stderr or ""))
    completed_set = set(completed)
    pending = [shard.shard_id for shard in shards if shard.shard_id not in completed_set]
    print(
        f"[RUN] completed shards ({len(completed)}/{len(shards)}): {_shard_summary(completed)}",
        file=sys.stderr,
    )
    print(f"[RUN] pending shards ({len(pending)}): {_shard_summary(pending)}", file=sys.stderr)
    print(
        f"[BLOCK] run: soft timeout after {cfg.run_timeout_s}s — "
        f"{len(completed)}/{len(shards)} shard(s) completed.",
        file=sys.stderr,
    )
    print(
        f"[NEXT] re-run `dfs-cli run` to resume the {len(pending)} remaining shard(s); "
        "raise `[tests].run_timeout_s` or split large shards.",
        file=sys.stderr,
    )
    return 1


def _report_soft_timeout(cfg: Config, exc: _SoftTimeout) -> int:
    _print_tail((exc.proc.stdout or "") + (exc.proc.stderr or ""))
    print(f"[BLOCK] run: soft timeout after {cfg.run_timeout_s}s.", file=sys.stderr)
    print(
        "[NEXT] raise `[tests].run_timeout_s`, use a narrower target or `fast_command`, "
        "then re-run `dfs-cli run`.",
        file=sys.stderr,
    )
    return 1


def _report_discovery_failed(exc: _DiscoveryFailed) -> int:
    _print_tail((exc.proc.stdout or "") + (exc.proc.stderr or ""))
    cause = f"`{' '.join(exc.argv)}` exited {exc.proc.returncode} during test discovery."
    print(f"[BLOCK] run: {cause}", file=sys.stderr)
    print("[NEXT] fix the discovery error above, then re-run `dfs-cli run`.", file=sys.stderr)
    return 1


def _resume_applicable(cfg: Config, target: str | None, acceptance: bool, label: str) -> bool:
    if not cfg.resume or acceptance or target is not None:
        return False
    if cfg.engine not in ("pytest", "go"):
        return False
    return not (cfg.fast_command and label == "fast")


def _run_resumable(
    root: pathlib.Path,
    cfg: Config,
    argv: list[str],
    label: str,
    record_receipt: bool,
    initial_tree: str,
    deadline: float | None,
) -> int:
    engine = cfg.engine
    try:
        shards = _build_shards(root, cfg, argv, label, deadline)
    except _DiscoveryFailed as exc:
        return _report_discovery_failed(exc)
    if not shards:
        reason = "pytest collected nothing" if engine == "pytest" else "go test found no test files"
        return _emit_empty_run_block(reason, acceptance=False)
    try:
        trusted, evidence = prepare_resume_progress(
            root, initial_tree, argv, [shard.shard_id for shard in shards]
        )
    except OSError as exc:
        raise RunError(f"could not rewrite legacy resume progress — {exc}",
                       "[NEXT] check permissions on the Git directory, then re-run `dfs-cli run`.") from exc
    trusted_set = set(trusted)
    completed = list(trusted)
    pending = [shard for shard in shards if shard.shard_id not in trusted_set]
    if completed:
        print(
            f"[RUN] resume: skipping {len(completed)}/{len(shards)} completed shard(s): "
            f"{_shard_summary(completed)}",
            file=sys.stderr,
            flush=True,
        )
    results, timed_out = _run_pending_shards(
        root, pending, initial_tree, argv, completed, evidence, engine, len(shards), deadline
    )
    if timed_out:
        return _report_shard_timeout(cfg, results, shards, completed)
    failed_shards = [shard.shard_id for shard, proc in results if proc.returncode != 0]
    if results:
        combined = _combine_shard_results(results)
    else:
        combined = subprocess.CompletedProcess(list(argv), 0, "", "")
    rc = _verify_and_record(
        root, combined, argv, label, initial_tree,
        acceptance=False, engine=engine, record_receipt=record_receipt,
        failed_shards=failed_shards or None,
        positive_evidence=sum(evidence.values()),
    )
    if rc == 0:
        clear_progress(root)
    return rc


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


def _emit_empty_run_block(reason: str, *, acceptance: bool) -> int:
    print(f"[BLOCK] run: zero test cases executed — {reason}.", file=sys.stderr)
    hint = "configure a command that runs real checks" if acceptance else "point the target at real tests"
    print(f"[NEXT] {hint}; an empty run is not a pass.", file=sys.stderr)
    return 1


def _verify_and_record(root: pathlib.Path, proc: subprocess.CompletedProcess[str],
                       argv: list[str], label: str, initial_tree: str,
                       *, acceptance: bool, engine: str, record_receipt: bool = True,
                       failed_modules: list[str] | None = None,
                       failed_shards: list[str] | None = None,
                       positive_evidence: int | None = None) -> int:
    """Turn the engine result into a receipt or a two-line block."""
    invocation = "dfs-cli run" + ("" if label == "all" else f" {label}")
    combined = (proc.stdout or "") + (proc.stderr or "")
    _print_tail(combined)

    # Zero-case detection comes first: "no tests ran" is a different problem from "tests failed",
    # and pytest/unittest report it with a non-zero code that would otherwise mask the real cause.
    reason = _empty_run_reason(engine, combined)
    if positive_evidence is not None and positive_evidence > 0:
        reason = None
    elif positive_evidence is not None and reason is None and proc.returncode == 0:
        reason = "no positive test evidence"
    if reason:
        return _emit_empty_run_block(reason, acceptance=acceptance)

    if proc.returncode != 0:
        if failed_shards:
            cause = f"test shard(s) failed: {', '.join(failed_shards)} (exit {proc.returncode})."
        elif failed_modules:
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


def _try_reuse(root: pathlib.Path, cached: LastPass, fresh: bool) -> int | None:
    timestamp = None if fresh else cached.timestamp()
    if timestamp is not None and _snapshot(root) == cached.tree:
        record_pass(root, cached.tree, "all", timestamp)
        print(f"reused: all @ tree {cached.tree[:10]} (not rerun)")
        return 0
    return None


def _run_with_local_reuse(
    root: pathlib.Path, cfg: Config, argv: list[str], tree: str, deadline: float | None, *, fresh: bool,
) -> int | None:
    if not cfg.reuse_full or cfg.resume or cfg.engine != "go" or not full_go_command(argv):
        return None
    if not (root / "go.mod").is_file():
        return None
    invocations = fresh_go_invocations(_go_suite_invocations(cfg, root, argv, None))
    fingerprint = runner_inputs(root, invocations, deadline)
    if fingerprint is None:
        return None
    cached = LastPass.resolve(root, tree, fingerprint)
    if cached is not None:
        reused = _try_reuse(root, cached, fresh)
        if reused is not None:
            return reused
        if not cached.discard():
            cached = None
    invalidate_pass(root, tree)
    proc, failed_modules = _spawn_all(invocations, root, deadline=deadline)
    rc = _verify_and_record(
        root, proc, invocations[0][0], "all", tree,
        acceptance=False, engine="go", record_receipt=True, failed_modules=failed_modules,
    )
    if rc == 0 and cached and runner_inputs(root, invocations, deadline) == fingerprint:
        cached.record(load_state(root).verified_at, (proc.stdout or "") + (proc.stderr or ""))
    return rc


def run(
    root: pathlib.Path, target: str | None = None, *, acceptance: bool = False,
    base: pathlib.Path | None = None, fresh: bool = False,
) -> int:
    """Execute the locked test template and issue a tree-hash receipt on success."""
    try:
        cfg = load_config(root)
    except ConfigError as exc:
        print(f"[BLOCK] run: cannot load .dfs.toml — {exc}", file=sys.stderr)
        print("[NEXT] fix .dfs.toml so it parses, then re-run `dfs-cli run`.", file=sys.stderr)
        return 1

    try:
        deadline = time.monotonic() + cfg.run_timeout_s if cfg.run_timeout_s > 0 else None
        if acceptance:
            argv, label, record_receipt = _plan_acceptance(cfg, target)
        else:
            cfg, full = _resolve_entry(cfg, root, target, base)
            argv, label, record_receipt = _plan(cfg, root, target, base=base, full=full)
        initial_tree = _snapshot(root)
        if target is None and not acceptance and label == "all":
            result = _run_with_local_reuse(root, cfg, argv, initial_tree, deadline, fresh=fresh)
            if result is not None:
                return result
        if _resume_applicable(cfg, target, acceptance, label):
            return _run_resumable(
                root, cfg, argv, label, record_receipt, initial_tree, deadline
            )
        invocations = [(argv, "")] if acceptance else _go_suite_invocations(cfg, root, argv, target)
        proc, failed_modules = _spawn_all(invocations, root, deadline=deadline)
        engine = engine_for(argv) if acceptance else cfg.engine
        return _verify_and_record(
            root, proc, argv, label, initial_tree,
            acceptance=acceptance, engine=engine, record_receipt=record_receipt,
            failed_modules=failed_modules,
        )
    except _SoftTimeout as exc:
        return _report_soft_timeout(cfg, exc)
    except RunError as exc:
        print(f"[BLOCK] run: {exc.message}", file=sys.stderr)
        print(exc.hint, file=sys.stderr)
        return 1
