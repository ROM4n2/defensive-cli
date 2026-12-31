package cli

import (
	"fmt"
	"io"
)

func printHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: dfs-cli [-C DIR] <run|check|handoff|receipt|install|inspect> ...")
	fmt.Fprintln(w, "  run [TARGET] [--filter PATTERN] [--acceptance|--discover|--fresh]  run tests and issue a tree-hash receipt")
	fmt.Fprintln(w, "  check --mode stop|pre-commit|ci|pre-push [--only STEP] [--emit-baseline] [--ratchet-guard] [--structure-base REV]  audit gate")
	fmt.Fprintln(w, "  receipt [--format text|markdown|json] [--markdown] [--json] [--no-tree]  read-only receipt summary")
	fmt.Fprintln(w, "  inspect [--toml|--schema|--impact|--events|--stats] [--json]  read-only discovery and .dfs.toml schema")
	fmt.Fprintln(w, "  handoff rotate|verify [--target DIR] [--json]  session handoff rotation and verification")
	fmt.Fprintln(w, "  install [--target DIR] [--agent none|claude|pi] [--dry-run] [--print]  mount overlay hooks")
	fmt.Fprintln(w, "  version (alias of --version)  print CLI version")
	fmt.Fprintln(w, "  tips: `dfs-cli <command> --help` for details; `dfs-cli inspect --schema` for all .dfs.toml options")
}

func printRunHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: dfs-cli [-C DIR] run [TARGET] [--filter PATTERN] [--acceptance|--discover|--fresh]")
	fmt.Fprintln(w, "  (default entry)    use `dfs-cli run` for routine verification; call native runner only for special diagnostics/unsupported flags")
	fmt.Fprintln(w, "  (no args)          run configured/auto-admitted suite and issue a Stop receipt")
	fmt.Fprintln(w, "  TARGET             fresh targeted feedback (never updates Stop receipt; complete Go package passes may save reusable UnitProof for the next bare run)")
	fmt.Fprintln(w, "  --filter PATTERN   cross-language test filter (go -run, pytest -k, vitest/jest -t; never writes reusable unit proof)")
	fmt.Fprintln(w, "  --fresh            bypass cache and impact selection for a full ordinary run")
	fmt.Fprintln(w, "  --acceptance       run `[tests].acceptance_command` (separate acceptance receipt)")
	fmt.Fprintln(w, "  --discover         list nested subproject manifests (read-only)")
	fmt.Fprintln(w, "  config: `dfs-cli inspect --toml` (repo proposal) | `dfs-cli inspect --schema` (all keys)")
}

func printCheckHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: dfs-cli [-C DIR] check --mode <stop|pre-commit|ci|pre-push> [FLAGS]")
	fmt.Fprintln(w, "  --mode MODE          gate mode (default: stop)")
	fmt.Fprintln(w, "  --only STEP          ci/pre-commit step: hygiene | structure | map-status | leak")
	fmt.Fprintln(w, "  --emit-baseline      write hygiene (or --only structure) debt baseline")
	fmt.Fprintln(w, "  --ratchet-guard      fail if allowed debt widened vs HEAD")
	fmt.Fprintln(w, "  --structure-base REV compare Python structure findings against base commit")
	fmt.Fprintln(w, "  --budget-s N         pre-push time budget in seconds (default: 180)")
	fmt.Fprintln(w, "  --range SPEC         explicit git revision range for pre-push")
	fmt.Fprintln(w, "  --require-acceptance require local acceptance receipt (standalone)")
	fmt.Fprintln(w, "  --claude-hook|--pi-hook  emit host-native Stop hook JSON")
	fmt.Fprintln(w, "  config: `dfs-cli inspect --schema` for [gate] and [leak] options")
}

func printReceiptHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: dfs-cli [-C DIR] receipt [--format text|markdown|json] [--markdown] [--json] [--no-tree]")
	fmt.Fprintln(w, "  --format FMT   output format: text (default), markdown, or json")
	fmt.Fprintln(w, "  --markdown     PR-pasteable Markdown summary (omits argv and CLI notices)")
	fmt.Fprintln(w, "  --json         machine-readable redacted JSON (schema_version=1, read-only)")
	fmt.Fprintln(w, "  --no-tree      skip live worktree tree hashing (returns stored receipt metadata; status=unknown)")
	fmt.Fprintln(w, "  notes: strictly read-only; never runs tests, writes git objects, or issues a receipt")
	fmt.Fprintln(w, "  diagnostics: `dfs-cli inspect --events` (anomalies) | `dfs-cli inspect --stats` (timings)")
}

func printHandoffHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: dfs-cli [-C DIR] handoff <rotate|verify> [--target DIR] [--json]")
	fmt.Fprintln(w, "  rotate         move .dfs/handoff.md -> .dfs/handoff.prev.md and scaffold frontmatter")
	fmt.Fprintln(w, "  verify         check .dfs/handoff.md exists, is git-ignored, and matches HEAD/branch")
	fmt.Fprintln(w, "  --target DIR   repository path (default: current directory)")
	fmt.Fprintln(w, "  --json         machine-readable rotate output (includes updated_at)")
	fmt.Fprintln(w, "  notes: Private Zone (.dfs/) must be excluded via .git/info/exclude, never .gitignore")
}

func printInstallHelp(w io.Writer) {
	fmt.Fprintln(w, "usage: dfs-cli [-C DIR] install [--target DIR] [--agent none|claude|pi] [--dry-run] [--print]")
	fmt.Fprintln(w, "  --target DIR    target Git repository (default: current directory)")
	fmt.Fprintln(w, "  --agent AGENT   Stop hook integration: none | claude | pi (default: none)")
	fmt.Fprintln(w, "  --dry-run       preview planned hook/config changes without writing")
	fmt.Fprintln(w, "  --print         print hook snippet to stdout without installing")
	fmt.Fprintln(w, "  notes: mounts overlay hooks calling `dfs-cli` from PATH; never vendors scripts")
}
