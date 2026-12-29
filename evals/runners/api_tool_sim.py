"""Zero-dependency OpenAI-compatible Chat Completions tool-calling runner."""
from __future__ import annotations

import concurrent.futures
import json
import os
import pathlib
import time
import urllib.error
import urllib.request
from typing import Any

from evals.graders.static_budget import (
    EXPECTED_SKILLS,
    estimate_approx_tokens,
    parse_frontmatter,
    validate_pack,
)

VALID_CATEGORIES = frozenset(
    {"l1_positive", "fast_path", "compound", "confusable", "l2_explicit"}
)



def load_routing_cases(
    cases_path: pathlib.Path,
    category: str | None = None,
    case_id: str | None = None,
    names: tuple[str, ...] = EXPECTED_SKILLS,
) -> list[dict[str, Any]]:
    """Load and validate routing cases from JSONL."""
    cases: list[dict[str, Any]] = []
    seen_ids: set[str] = set()
    for lineno, raw in enumerate(cases_path.read_text(encoding="utf-8").splitlines(), 1):
        line = raw.strip()
        if not line:
            continue
        item = json.loads(line)
        cid = item["id"]
        if cid in seen_ids:
            raise ValueError(f"Duplicate case id {cid!r} at line {lineno}")
        seen_ids.add(cid)
        if item["category"] not in VALID_CATEGORIES:
            raise ValueError(f"Invalid category {item['category']!r} in {cid}")
        if item["expected_skill"] not in (*names, "NONE"):
            raise ValueError(f"Invalid expected_skill {item['expected_skill']!r} in {cid}")
        forbidden = item.get("forbidden_skills", [])
        if not isinstance(forbidden, list) or any(x not in names or x == item["expected_skill"] for x in forbidden):
            raise ValueError(f"Invalid forbidden_skills in {cid}")
        cases.append(item)

    if category:
        cases = [c for c in cases if c["category"] == category]
    if case_id:
        cases = [c for c in cases if c["id"] == case_id]
    if not cases:
        raise ValueError("No matching routing cases")
    return cases


def build_system_prompt(entry_file: pathlib.Path, skills_dir: pathlib.Path, names: tuple[str, ...] = EXPECTED_SKILLS) -> str:
    """Inject live L0 entry rules and selected dfs-* skill summaries into system prompt."""
    validate_pack(skills_dir, names)
    l0_rules = entry_file.read_text(encoding="utf-8").strip()
    skill_lines: list[str] = []
    for name in names:
        sm = skills_dir / name / "SKILL.md"
        meta, _ = parse_frontmatter(sm.read_text(encoding="utf-8"))
        desc = meta.get("description", "").strip()
        skill_lines.append(f"- {name}: {desc}")

    harness_block = (
        "\n\n---\n"
        "## Routing Evaluation Harness\n"
        "Available DFS skills:\n"
        + "\n".join(skill_lines)
        + "\n\nInstruction: Evaluate the user prompt and repository context above. "
        "If a DFS skill applies for the first step, call the `load_skill` tool with "
        "the exact `skill_name` and a short `reason`. If Trivial Fast-Path or no DFS "
        "skill applies, reply briefly in plain text without calling `load_skill`."
    )
    return l0_rules + harness_block


def build_tool_schema(names: tuple[str, ...] = EXPECTED_SKILLS) -> list[dict[str, Any]]:
    """Return the single OpenAI-compatible load_skill tool definition."""
    return [
        {
            "type": "function",
            "function": {
                "name": "load_skill",
                "description": "Load the single most appropriate DFS skill for the first step.",
                "parameters": {
                    "type": "object",
                    "properties": {
                        "skill_name": {"type": "string", "enum": list(names)},
                        "reason": {"type": "string"},
                    },
                    "required": ["skill_name", "reason"],
                },
            },
        }
    ]


def format_user_message(case: dict[str, Any]) -> str:
    """Format a routing case with compact repo_signals prefix."""
    sig = case.get("repo_signals", {})
    branch = sig.get("branch", "main")
    has_plan = str(bool(sig.get("has_plan", False))).lower()
    has_receipt = str(bool(sig.get("has_receipt", False))).lower()
    parts = [f"branch={branch}", f"has_plan={has_plan}", f"has_receipt={has_receipt}"]
    return f"[Repo Context: {', '.join(parts)}]\n\n{case['prompt']}"


def build_payload(
    system_prompt: str, case: dict[str, Any], model: str, temperature: float,
    names: tuple[str, ...] = EXPECTED_SKILLS,
) -> dict[str, Any]:
    """Build an OpenAI-compatible Chat Completions request payload."""
    return {
        "model": model,
        "temperature": temperature,
        "messages": [
            {"role": "system", "content": system_prompt},
            {"role": "user", "content": format_user_message(case)},
        ],
        "tools": build_tool_schema(names),
        "tool_choice": "auto",
    }


def parse_tool_decision(resp_json: dict[str, Any], names: tuple[str, ...] = EXPECTED_SKILLS) -> tuple[str, str]:
    """Extract (skill_name_or_NONE_or_INVALID, reason) from Chat Completions JSON."""
    choices = resp_json.get("choices") or []
    if not choices:
        return "INVALID:empty_choices", ""
    msg = choices[0].get("message") or {}
    tool_calls = msg.get("tool_calls") or []
    if not tool_calls:
        content = (msg.get("content") or "").strip().replace("\n", " ")
        return "NONE", content[:120]

    first = tool_calls[0]
    fn = first.get("function") or {}
    if fn.get("name") != "load_skill":
        return f"INVALID:tool={fn.get('name')}", ""
    raw_args = fn.get("arguments", "")
    try:
        args = json.loads(raw_args) if isinstance(raw_args, str) else raw_args
        skill = args.get("skill_name", "")
        reason = str(args.get("reason", ""))[:160]
    except Exception:
        return f"INVALID:{str(raw_args)[:60]}", ""
    if skill not in names:
        return f"INVALID:{skill}", reason
    return skill, reason


def call_chat_completions(
    base_url: str, api_key: str, payload: dict[str, Any], max_retries: int = 3
) -> tuple[dict[str, Any], float]:
    """POST /chat/completions with exponential backoff on HTTP 429/5xx."""
    url = f"{base_url.rstrip('/')}/chat/completions"
    body = json.dumps(payload).encode("utf-8")
    headers = {
        "Content-Type": "application/json",
        "Authorization": f"Bearer {api_key}",
    }
    for attempt in range(max_retries + 1):
        req = urllib.request.Request(url, data=body, headers=headers, method="POST")
        t0 = time.perf_counter()
        try:
            with urllib.request.urlopen(req, timeout=60) as resp:
                data = json.loads(resp.read().decode("utf-8"))
                return data, (time.perf_counter() - t0) * 1000.0
        except urllib.error.HTTPError as exc:
            if exc.code in (429, 500, 502, 503, 504) and attempt < max_retries:
                time.sleep(0.5 * (2**attempt))
                continue
            raise RuntimeError(f"HTTP {exc.code} calling {url}") from None
    raise RuntimeError("Exhausted retries")


def resolve_api_config(
    model: str | None = None, base_url: str | None = None
) -> tuple[str, str, str]:
    """Resolve (api_key, base_url, model) strictly from env vars/defaults."""
    api_key = os.environ.get("DFS_EVAL_API_KEY") or os.environ.get("DEEPSEEK_API_KEY") or ""
    url = base_url or os.environ.get("DFS_EVAL_BASE_URL") or "https://api.deepseek.com/v1"
    mdl = model or os.environ.get("DFS_EVAL_MODEL") or "deepseek-flash"
    return api_key, url, mdl


def run_dry_run(
    cases: list[dict[str, Any]],
    entry_file: pathlib.Path,
    skills_dir: pathlib.Path,
    model: str,
    temperature: float,
    names: tuple[str, ...] = EXPECTED_SKILLS,
) -> dict[str, Any]:
    """Validate schema and build sample payloads with zero network calls."""
    sys_prompt = build_system_prompt(entry_file, skills_dir, names)
    samples = [build_payload(sys_prompt, c, model, temperature, names) for c in cases[:2]]
    return {
        "mode": "dry-run",
        "case_count": len(cases),
        "system_prompt_approx_tokens": estimate_approx_tokens(sys_prompt),
        "model": model,
        "temperature": temperature,
        "sample_payloads": samples,
    }


def run_live_trials(
    cases: list[dict[str, Any]],
    entry_file: pathlib.Path,
    skills_dir: pathlib.Path,
    base_url: str,
    api_key: str,
    model: str,
    trials: int = 1,
    temperature: float = 0.0,
    concurrency: int = 4,
    names: tuple[str, ...] = EXPECTED_SKILLS,
) -> list[dict[str, Any]]:
    """Execute routing trials concurrently and return raw trial records."""
    if not api_key:
        raise RuntimeError("Missing DFS_EVAL_API_KEY or DEEPSEEK_API_KEY in environment")
    sys_prompt = build_system_prompt(entry_file, skills_dir, names)
    tasks = [(c, t) for c in cases for t in range(trials)]

    def _run_one(item: tuple[dict[str, Any], int]) -> dict[str, Any]:
        case, trial_idx = item
        payload = build_payload(sys_prompt, case, model, temperature, names)
        resp, latency_ms = call_chat_completions(base_url, api_key, payload)
        actual, reason = parse_tool_decision(resp, names)
        usage = resp.get("usage") or {}
        return {
            "id": case["id"],
            "category": case["category"],
            "trial": trial_idx,
            "expected": case["expected_skill"],
            "actual": actual,
            "forbidden_skills": case.get("forbidden_skills", []),
            "reason": reason,
            "latency_ms": round(latency_ms, 1),
            "usage": {
                "prompt_tokens": int(usage.get("prompt_tokens", 0)),
                "completion_tokens": int(usage.get("completion_tokens", 0)),
                "prompt_cache_hit_tokens": int(usage.get("prompt_cache_hit_tokens", 0)),
            },
        }

    with concurrent.futures.ThreadPoolExecutor(max_workers=max(1, concurrency)) as pool:
        return list(pool.map(_run_one, tasks))
