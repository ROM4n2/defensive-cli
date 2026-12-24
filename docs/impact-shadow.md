# Go import-impact shadow plan

`dfs-cli inspect --impact` is explicit and advisory. It does not change plain
`inspect`, `inspect --toml`, `run --discover`, or scoped-run semantics.
It issues no receipt, executes no test, installs no dependency, and never
authorizes a smaller test suite.

The starting point is the last full `all` receipt tree, not HEAD, including
committed but unverified modifications. Missing/invalid receipt, an
unavailable delta, added/deleted/renamed files, untracked files, non-Go
resources or shared configuration changes, mixed/nested modules, custom test
entrypoints, workspace or replacement declarations all produce a full-suite
fallback. No graph probe runs for an unsupported or empty delta.

For a candidate Go-only repository, the command invokes the native
`go list -deps -test -json=...` projection once, using a scratch copy of
the root module/sum files, readonly module mode, local toolchain, workspace
and user Go configuration disabled, cgo disabled to avoid compiler/pkg-config calls, and network dependency fetching disabled.
It may populate the normal Go metadata/build cache. The project checkout,
index and receipts are not changed. The probe is limited to 15 seconds,
8 MiB per stream and 20,000 package records, and errors do not expose raw
tool or environment diagnostics. A cold/missing dependency cache falls back.
It estimates affected packages through transitive reverse import edges
including internal/external test imports; unmapped files and incomplete
graphs fall back. Only a bounded package summary is printed.

**The full suite remains mandatory even when candidates are found.** The
current graph does not attest to the previous graph, Go toolchain or environment
identity, cgo/build tags, ignored/generated files, dynamic resources or filesystem
dependencies; cross-process tests may execute a package without importing it.
Git's read-only delta is advisory, not the signed worktree snapshot used by
run. A future execution adapter needs versioned graph/provenance from verified
full runs, explicit dynamic dependency coverage (including E2E), oracle
comparisons, and full fallback on uncertainty. Python and Node are not yet
supported by this graph adapter. Do not turn this report into an automatic
`tests.scopes` generator.
