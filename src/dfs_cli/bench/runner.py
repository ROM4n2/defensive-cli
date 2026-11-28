"""Multi-language automated benchmark and race detector (`dfs-cli bench`)."""
from __future__ import annotations

import argparse
import pathlib
import subprocess
import sys


def detect_language(root: pathlib.Path) -> str:
    """Detect dominant tech stack from workspace manifest files."""
    if (root / "go.mod").exists():
        return "go"
    if (root / "pyproject.toml").exists() or (root / "setup.py").exists() or (root / "requirements.txt").exists():
        return "python"
    if (root / "CMakeLists.txt").exists() or (root / "Makefile").exists():
        return "cpp"
    return "unknown"


def _run_cmd(cmd: list[str], cwd: pathlib.Path) -> tuple[int, str]:
    print(f"[RUN] {' '.join(cmd)} (cwd: {cwd})")
    try:
        proc = subprocess.run(
            cmd,
            cwd=str(cwd),
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
            encoding="utf-8",
            errors="replace",
            check=False,
        )
        return proc.returncode, proc.stdout
    except FileNotFoundError as exc:
        return 2, f"[ERROR] Command not found: {exc}"
    except Exception as exc:
        return 2, f"[ERROR] Execution failed: {exc}"


def _run_go(root: pathlib.Path, bench_pattern: str, check_race: bool) -> int:
    if check_race:
        code, out = _run_cmd(["go", "test", "-race", "./..."], root)
        print(out)
        if code != 0:
            print("[FAIL] Data race detected; aborting benchmark run.", file=sys.stderr)
            return 1 if code != 2 else 2
        print("[PASS] Data race check clean.")
    code, out = _run_cmd(["go", "test", f"-bench={bench_pattern}", "-benchmem", "-count=5", "./..."], root)
    print(out)
    return 0 if code == 0 else (2 if code == 2 else 1)


def _run_python(root: pathlib.Path, bench_pattern: str) -> int:
    check_code, _ = _run_cmd([sys.executable, "-m", "pytest", "--version"], root)
    if check_code == 0:
        cmd = [sys.executable, "-m", "pytest", "-k", bench_pattern, "--benchmark-only", "-v"]
        code, out = _run_cmd(cmd, root)
        if code == 0:
            print(out)
            return 0
    cmd = [sys.executable, "-m", "cProfile", "-s", "cumtime", "-m", "unittest"]
    code, out = _run_cmd(cmd, root)
    print("\n".join(out.splitlines()[:35]))
    return 0 if code == 0 else (2 if code == 2 else 1)


def _run_cpp(root: pathlib.Path) -> int:
    build_dir = root / "build"
    if not build_dir.is_dir():
        print("[ERROR] C++ build directory not found; configure with cmake first.", file=sys.stderr)
        return 2
    code, out = _run_cmd(["cmake", "--build", str(build_dir), "--target", "run_benchmarks"], root)
    print(out)
    return 0 if code == 0 else (2 if code == 2 else 1)


def cmd_bench(args: argparse.Namespace) -> int:
    raw_dir = args.dir if args.dir != "." else (getattr(args, "global_cwd", None) or ".")
    root = pathlib.Path(raw_dir).resolve()
    if not root.is_dir():
        print(f"[ERROR] Target directory does not exist: {root}", file=sys.stderr)
        return 2
    lang = detect_language(root) if args.lang == "auto" else args.lang
    print(f"[BENCH] stack={lang} root={root}")
    if lang == "go":
        return _run_go(root, args.bench, args.race)
    if lang == "python":
        return _run_python(root, args.bench)
    if lang == "cpp":
        return _run_cpp(root)
    print("[ERROR] Could not detect supported language stack (go/python/cpp).", file=sys.stderr)
    return 2
