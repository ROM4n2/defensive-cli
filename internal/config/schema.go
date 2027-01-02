package config

// ConfigSchemaTOML returns the authoritative, commented-only `.dfs.toml`
// reference for this binary version. Every non-empty line is a TOML comment so
// the output parses cleanly as an empty table even if redirected directly.
func ConfigSchemaTOML() string {
	return `# dfs-cli .dfs.toml schema reference (read-only; commented-only template)
# Generate a repo-specific proposal with: dfs-cli inspect --toml
# Note: .dfs.toml is a protected path — agents should propose edits for user approval.
#
# [tests]
# command = ["go", "test", "./..."]           # full test command array (no shell)
# fast_command = ["go", "test", "./pkg/..."]  # optional fast layer (not full proof)
# acceptance_command = ["go", "test", "./..."] # independent acceptance (` + "`run --acceptance`" + `)
# resume = false                              # shard checkpoint resume (Go/pytest)
# run_timeout_s = 180                         # soft timeout in seconds
# reuse_full = false                          # legacy single-entry Go full cache
#
# [tests.scopes]                              # explicit path -> command rules (beats auto-impact)
# allow_no_tests = false                      # allow no_test_paths to skip tests
# no_test_paths = ["docs/**", "*.md"]         # prose-only paths when allow_no_tests = true
# shared_paths = ["internal/shared/**"]       # extra paths forcing full suite
# [[tests.scopes.rules]]
# name = "ui-app"                             # [a-zA-Z0-9._-]+
# paths = ["ui-app/**"]                       # relative forward-slash globs
# command = ["go", "-C", "ui-app", "test", "./..."] # or omit if allow_no_tests = true
# allow_no_tests = false
#
# [tests.impact]                              # default: mode = "auto" on single-ecosystem roots
# mode = "auto"                               # "auto" | "on" | "off"
# enabled = true                              # legacy alias (conflicts with conflicting mode)
# adapter = "auto"                            # "auto" | "go" | "vitest" | "jest" | "pytest"
# max_affected_ratio = 0.6                    # (0, 1]; above this falls back to full suite
# always_run = ["./tests/smoke"]              # packages/targets run on every non-fresh run
# [[tests.impact.triggers]]
# name = "e2e-cli"                            # [a-zA-Z0-9._-]+
# paths = ["cmd/**", "internal/**"]           # relative forward-slash globs
# packages = ["./tests/e2e"]                  # Go packages (cannot combine with targets)
# targets = ["tests/e2e.test.ts"]             # Node/Python targets (cannot combine with packages)
# all = false                                 # true forces full suite when paths match
# cacheable = false                           # defaults false; true binds entire tree
#
# [tests.cache]
# env_keys = []                               # omitted = full env hash (recommended default)
# strict_env = false                          # true strips undeclared env from both hash and test subprocesses
# max_full_entries = 8                        # full-tree LRU entries (1..32)
#
# [[tests.go_modules]]                        # optional host-platform constraints for multi-module Go repos
# path = "desktop-native"                     # exact normalized module path ("." or "sub/mod"; no globs)
# platforms = ["windows"]                     # Go GOOS or GOOS/GOARCH specs (e.g. "linux", "darwin/arm64")
# reason = "Windows-only native UI"           # optional single-line note (<= 160 chars)
#
# [gate]
# protected_paths = [".github/workflows/**", ".dfs.toml", ".githooks/**", ".git/hooks/**"]
# skip_markers = ["t.Skip(", "pytest.mark.skip", "it.skip("] # overrides defaults if set
# max_files = 30                              # Stop diff budget (file count)
# max_changed_lines = 900                     # Stop diff budget (added + deleted lines)
# max_stop_failures = 3                       # consecutive Stop blocks before halting
# map_max_stale_commits = 20                  # repo-map staleness threshold (CI)
#
# [gate.hygiene]                              # optional pre-commit & ci hygiene rules
# forbid_filenames = ["*_wave_*", "re:^tmp_"] # globs (**, *, ?, [0-9]) or "re:<regex>"
# [gate.hygiene.max_lines_by_glob]            # per-glob line caps merged with repo_hygiene.json
# "ui/**/*.tsx" = 300                         # strictest matching limit wins
#
# [leak]
# extra_patterns = ["INTERNAL-[0-9]{4}"]      # additional secret regexes
`
}
