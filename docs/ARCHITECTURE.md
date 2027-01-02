# DFS CLI Architecture & Module Structure

> **Purpose**: Single authoritative structure map for `dfs-cli`. Every agent changing Go architecture, adding packages/files, introducing dependencies, or modifying public contracts MUST read this document before editing code.
> **Normative ADRs**: [ADR-0001](adr/0001-go-migration.md) (Migration Baseline), [ADR-0002](adr/0002-go-architecture.md) (4-Layer Monolith & Tests), [ADR-0003](adr/0003-go-dependency-waiver.md) (`go-toml/v2`), [ADR-0004](adr/0004-python-parser-dependency-waiver.md) (Grove AST), [ADR-0005](adr/0005-next-wave-scoped-testing-concurrency-and-reuse.md) (Next-Wave Scoped Run, Concurrency, Pre-Push & Reuse).

---

## 1. Progressive-Disclosure Reading Route

Do not read the entire codebase upfront. Traverse strictly by layer of intent:

| Level | Document | When to Read |
|---|---|---|
| **L0** | [AGENTS.md](../AGENTS.md) | Always (entry invariants, binary exit codes, `[BLOCK]`/`[NEXT]`, routing table) |
| **L1** | `docs/ARCHITECTURE.md` (this file) | Before adding/splitting files, defining interfaces, adding deps, or changing command orchestration |
| **L2** | [docs/adr/README.md](adr/README.md) & relevant `docs/specs/*.md` | Before changing gate semantics, test scope, receipts, concurrency, hooks, or migration/cutover contracts |
| **L3** | Target package + `tests/architecture/architecture_test.go` | Directly before editing code |

---

## 2. Four-Layer One-Way Dependency Graph

Enforced mechanically on both Linux and Windows by `go test ./tests/architecture`:

```text
  +----------------------------------------------------------+
  |  Interaction Layer                                       |
  |  cmd/dfs-cli, internal/cli, internal/output              |
  |  (CLI flags, routing, rendering, hook JSON, exit codes)  |
  +----------------------------+-----------------------------+
                               | (allowed: Interaction -> Application | Infrastructure)
                               | (FORBIDDEN: Interaction -> Capability directly)
                               v
  +----------------------------------------------------------+
  |  Application Layer (USE-CASE ISOLATED: NO CROSS-IMPORTS) |
  |  internal/run | internal/check | internal/install        |
  |  internal/handoff | internal/receiptview                 |
  +-------------+-----------------------------+--------------+
                |                             |
                v                             v
  +---------------------------+   +--------------------------+
  |  Capability Layer         |   |  Infrastructure Layer    |
  |  (Pure rules, ZERO I/O)   |   |  (External facts & I/O)  |
  |  internal/testplan        |   |  internal/config         |
  |  internal/engine          |   |  internal/git            |
  |  internal/gate            |   |  internal/process        |
  |  internal/receipt         |   |  internal/storage        |
  |  internal/reuse           |   |  internal/fsio           |
  |  internal/audit/{hygiene, |   |                          |
  |   leak,repomap,structure} |   |  (NEVER imports upper    |
  |  (Capability -> Capability|   |   layers or Capability)  |
  |   allowed; NO Infra!)     |   |                          |
  +---------------------------+   +--------------------------+
```

**Hard rules enforced by `architecture_test.go`**:
1. Every new production package MUST be explicitly classified in `defaultRules()` (`tests/architecture/architecture_test.go`). Unclassified packages fail CI automatically.
2. Application packages (`run`, `check`, `install`, `handoff`, `receiptview`) MUST NOT import each other directly or transitively via any shared package.
3. Capability packages MUST NOT import Infrastructure (`git`, `process`, `storage`, `config`, `fsio`).
4. Infrastructure packages MUST NOT import Capability, Application, or Interaction.
5. Interaction packages (`cli`, `output`) MUST NOT import Capability directly — route through Application.

---

## 3. Package Ownership & Anti-God-File Guardrails

### Ownership Matrix

| Layer | Package | Single Responsibility | Explicit Non-Responsibilities |
|---|---|---|---|
| Interaction | `cmd/dfs-cli` | Thin `main()` entry (~10 LOC) | Zero flag parsing or logic |
| Interaction | `internal/cli` | Flag parsing, subcommand dispatch, hook JSON | Zero gate rules or subprocess execution |
| Interaction | `internal/output` | Bounded formatting, `[BLOCK]`/`[NEXT]`, diagnostics | Zero control-flow decisions |
| Application | `internal/run` | `run` lifecycle: snapshot -> scope/reuse/resume -> exec -> receipt; read-only `inspect` entrypoint discovery | Never called by `check`; no TOML decoding |
| Application | `internal/check` | `stop`, `pre-commit`, `pre-push`, `ci`, baseline orchestration | Never invokes `run` or test suites |
| Application | `internal/install` | Overlay Git hooks & agent Stop hook templates | Never embeds gate logic in hooks |
| Application | `internal/handoff` | Handoff file rotation & verification | Never writes Stop receipts |
| Application | `internal/receiptview` | Read-only `receipt` rendering: reads stored receipt + worktree facts, classifies via `receipt` (throwaway index/alternates for tree hashing) | Never executes tests, refreshes timestamps, issues receipts, or mutates worktree/index/object DB |
| Capability | `internal/testplan` | Target validation, subproject discovery, scoped selection (`#39`) | Zero Git/process execution |
| Capability | `internal/engine` | Engine classification, spawn env, empty-run detection | Zero subprocess lifecycle |
| Capability | `internal/gate` | Stop gate evaluation, diff budget, skip markers, glob matching | Zero Git or disk I/O |
| Capability | `internal/receipt` | Receipt issuance & matching verdicts, acceptance key | Zero JSON/file persistence |
| Capability | `internal/reuse` | Resume shard selection & full-suite reuse eligibility | Zero disk reads/writes |
| Capability | `internal/audit/*` | Pure audit rules (`hygiene`, `leak`, `repomap`, `structure`) | Zero Git command execution |
| Infrastructure | `internal/config` | `.dfs.toml` schema decoding, validation & defaults; bounded static manifest facts | Zero gate/plan business decisions |
| Infrastructure | `internal/git` | Git subprocess facts (status, diff, snapshot, rev-list, cat-file) | Zero policy/verdict decisions |
| Infrastructure | `internal/process` | Cross-platform process tree execution, Job Object/PGID cleanup, streaming | Zero engine semantics |
| Infrastructure | `internal/storage` | Atomic persistence (`dfs-state.json`, progress, last-pass) | Zero eligibility/receipt rules |
| Infrastructure | `internal/fsio` | Atomic file writes & Windows retry helpers | Zero domain schemas |

### Current File-Size Hotspots & Anti-God-File Thresholds

Measured on `main` (2027-01-02, after the Wave 1 hotspot splits on top of `run.go` #155):

| File | Current LOC | Status & Mandatory Split Rule |
|---|---:|---|
| `internal/cli/cli.go` | 193 | **SPLIT DONE (2027-01-02)** — `check_cmd.go` (231), `handoff_cmd.go` (126), `install_cmd.go` (84); `var version` stays in `cli.go`. |
| `internal/audit/structure/analyze.go` | 288 | **SPLIT DONE (2027-01-02)** — `checks.go` (210) and `tolerance.go` (105). |
| `internal/run/resume.go` | 293 | **SPLIT DONE (2027-01-02)** — shard types/discovery/output combining live in `resume_shards.go` (275). |
| `internal/run/impact_run.go` | 305 | **SPLIT DONE (2027-01-02)** — `runFullWithImpactBaseline` and Go impact execution/settlement live in `impact_go_exec.go` (294, reusing `execution.go` helpers); `go.work` workspace validation/probing live in `impact_gowork.go` (299) and `impact_gowork_probe.go` (265). |
| `internal/run/impact_python.go` | 473 | **WATCH** — do not append new features here; place targeted proof logic in sibling `targeted_proof_python.go`. |
| `internal/run/run.go` | 482 | **SPLIT DONE (2027-01-01)** — `invocation`, `executeInvocations`, `timeoutBlocked`, `combineResults`, `aggregateResults` live in `run/execution.go` (159 LOC, with the shared `renderModuleOutputs`/`moduleLabel` aggregation helpers); scoped orchestration stays in `run/scope.go`; targeted Go/Python proof write-through lives in `targeted_proof.go` / `targeted_proof_python.go`; keep contract types + `Run()` orchestration here and do not regrow past 500. |
| `internal/config/config.go` | 466 | **WATCH** — Keep `[tests.scopes]` schema decoding in `config/scopes.go` and `go.work` detection in `config/gowork.go` (209). |
| `internal/audit/hygiene/hygiene.go` | 399 | Resolved by #78/#79 — rule evaluation, config/ratchet parsing (`config.go`) and patterns (`patterns.go`) are separate files. |
| `internal/check/audit.go` | 393 | Resolved by #78/#79 — `pre-push` in `check/push.go`, CI step scheduling in `check/ci_runner.go`, plus `structure.go` and `hygiene_audit.go`. |

**Anti-God-File Policy**:
1. **Hard review trigger**: Do not grow any single Go production file past **500 lines** without a concrete single-responsibility justification; **never** append a new feature to an existing file already >= 450 lines.
2. **Split by reason to change, not arbitrary line counts**: Each file owns one coherent concern (e.g., `check/push.go`, `check/ci_runner.go`, `testplan/scope.go`, `run/scope.go`, `config/scopes.go`).
3. **No catch-all packages**: Never create `internal/common`, `internal/utils`, or `internal/shared`.

---

## 4. Forward-Looking Extension Points (Small Consumer-Side Interfaces)

Keep interfaces **small (1–3 methods), consumer-owned, and justified by a real variation or test boundary** (ADR-0002). Do not build plugin frameworks or event buses.

| Extension Axis | Owner Package | Minimal Interface / Boundary | Enables Future Growth Without Touching Core |
|---|---|---|---|
| **Test Engines** | `internal/engine` / `internal/testplan` | Engine recognition + argv builder + empty-run/result interpreter per engine | Adding Rust (`cargo test`), Vitest, Jest, or custom runners without editing `run.go`, `receipt`, or `check` |
| **Scoped Test Selection (`#39`)** | `internal/testplan` (`scope.go`) | Pure `SelectScopes(input ScopeInput) ScopeDecision` + `PathMatcher` (reusing `gate.GlobToRegex`) | Adding monorepo path-mapping, language-specific dependency graphs, or opt-in `no_test_paths` without touching `gate`/`receipt` |
| **Check Audit Steps (`#43`)** | `internal/check` (`ci_runner.go`) | Narrow `type ciStep struct { Name string; Run func() ([]Event, bool) }` + bounded worker pool (`jobs` cap) | Adding new read-only CI audits or `doctor` checks with deterministic ordering and zero changes to `PreCommit` or `Stop` |
| **Anti-Leak Scan Targets (`V0`)** | `internal/audit/leak` (`push.go`) | Pure commit-diff/message line scanner consuming facts from `internal/git` | Supporting `pre-push`, `staged`, and `tree` scans from one single `patterns.go` rule set |
| **Persistence & Reuse** | `internal/run` / `internal/storage` | Narrow store interfaces near caller (like existing `progressStore` in `internal/run`) | Testing failure injection, Windows file locks, and optional future timing metadata (`dfs-run-timings.json`) without coupling to disk |

---

## 5. Reuse-First Policy (No Reinventing the Wheel)

Follow this strict **Ladder of Reuse** before writing new code:

1. **Native Tools & OS Primitives First**: Reuse `git` (`ls-files`, `diff`, `rev-list`, `grep`), `go test -p/-parallel`, `pytest`, Windows Job Objects, and Unix process groups. **Never** build a custom test scheduler, task runner, or daemon when native engine concurrency suffices.
2. **Go Standard Library**: Prefer stdlib (`sync`, `context`, `os/exec`, `encoding/json`, `regexp`, `slices`) over trivial third-party wrappers.
3. **Existing Internal Single Source of Truth**: Reuse `gate.GlobToRegex` (glob matching), `internal/process` (process-tree reaping), and `internal/audit/leak` (`patterns.go`) instead of writing a second copy.
4. **Mature, Vetted Open-Source Go Modules (via ADR Waiver)**: For genuinely non-trivial problems (e.g., TOML parsing -> `go-toml/v2` in [ADR-0003](adr/0003-go-dependency-waiver.md); Python AST -> Grove in [ADR-0004](adr/0004-python-parser-dependency-waiver.md); or future complex glob/sync needs such as `golang.org/x/sync/errgroup` or `github.com/bmatcuk/doublestar/v4`), **do not hand-roll a fragile custom implementation**. Propose a short ADR waiver specifying: concrete problem, license (MIT/BSD/Apache-2.0), pinned version, single owner package, and zero transitive bloat. Never pull heavyweight CLI/DI/workflow frameworks.

---

## 6. Verification Checklist for Structural Changes

Before marking any Go architectural or feature change complete:
- `go vet ./...` (and `go vet -tags pi_e2e ./...` when touching Pi paths)
- `go test -count=1 ./tests/architecture`
- `go test -count=1 ./...`
- `dfs-cli check --mode ci` (and bare `dfs-cli run` to record the Stop receipt)
