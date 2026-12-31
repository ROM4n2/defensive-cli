<div align="center">

# defensive-cli (dfs-cli)

**Local verification and delivery gates for AI coding agents. Less noise, stronger evidence.**

[![Release](https://img.shields.io/github/v/release/ROM4n2/defensive-cli?style=flat-square)](https://github.com/ROM4n2/defensive-cli/releases/latest)
[![CI](https://github.com/ROM4n2/defensive-cli/actions/workflows/ci.yml/badge.svg)](https://github.com/ROM4n2/defensive-cli/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![MIT](https://img.shields.io/badge/license-MIT-green?style=flat-square)](LICENSE)

[简体中文](README.md) | **English**

</div>

## Why DFS CLI?

An agent saying "done" is not evidence that the current code passed verification. DFS CLI combines tests, code hygiene, secret scanning and Stop gates in one native Go command-line tool. It complements existing agents and test frameworks rather than replacing them.

- **Trustworthy evidence:** worktree-bound receipts distinguish full, scoped and independent acceptance; worktree state stays isolated.
- **Less wasted work:** targeted tests, opt-in scoped selection, Go full-pass reuse and long-suite shard resume.
- **High-signal feedback:** deduplicated heartbeats, failure-focused summaries and actionable `[BLOCK]` / `[NEXT]`.
- **Progressive gates:** agent Stop, Git commit, optional pre-push checks and CI.

See **[FEATURES.md](FEATURES.md)** for the maintained capability catalog, usage and limitations.

## Install

Download the Windows x64 or Linux x64 binary from [GitHub Releases](https://github.com/ROM4n2/defensive-cli/releases/latest), verify `SHA256SUMS`, rename it to `dfs-cli.exe` or `dfs-cli` and put it on PATH (make it executable on Linux; recommended for CI workflows without Go). With Go 1.26+, you can also install via `go install` (the `/v5` module suffix applies starting from `v5.x.y` releases after `v5.5.0`):

```sh
go install github.com/ROM4n2/defensive-cli/v5/cmd/dfs-cli@latest
# or pin a release: go install github.com/ROM4n2/defensive-cli/v5/cmd/dfs-cli@v5.x.y
```

For `v5.5.0` and earlier tags, download the release binaries from GitHub Releases or build from a local checkout (main may include unreleased changes):

```sh
go build ./cmd/dfs-cli
# Put the resulting dfs-cli / dfs-cli.exe on PATH, then run dfs-cli --version
```

The CLI itself requires neither Python nor Node. Your target repository still needs Git and its own test toolchain.

## Quick start

In the target Git repository:

```sh
dfs-cli inspect                 # discover test entrypoints
dfs-cli install --agent claude  # Git pre-commit + Claude Code Stop
# For Pi, use dfs-cli install --agent pi instead
dfs-cli run                     # verify using the repository's configured strategy
dfs-cli receipt                 # inspect the verification scope and status
```

For small edits, start with targeted feedback: e.g. `dfs-cli run ./internal/check` (Go) or `dfs-cli run tests/test_api.py` (pytest). Targeted tests do not update the Stop receipt. At handoff, use bare `dfs-cli run` under the repository's policy; when scoped selection is enabled, uncertain scope falls back to full verification.

For unclear test entrypoints, use `dfs-cli inspect --toml` and review its proposal before editing `.dfs.toml`. Never redirect it into an existing configuration.

## Documentation

- [Features and configuration](FEATURES.md): capabilities, test selection, caching, heartbeats, gates and limitations.
- [Changelog](CHANGELOG.md): releases, unreleased changes and migration notes.
- [Architecture](docs/ARCHITECTURE.md) · [ADRs](docs/adr/README.md) · [Agent guidelines](AGENTS.md): contributor entrypoints.
- [defensive-skills](https://github.com/ROM4n2/defensive-skills): companion workflow skills.

MIT License · [LICENSE](LICENSE)
