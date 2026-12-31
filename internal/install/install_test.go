package install

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ROM4n2/defensive-cli/v5/internal/git"
)

func initRepo(t *testing.T) string {
	t.Helper()
	gitConfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(gitConfig, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", gitConfig)
	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "main")
	runGit(t, repo, "config", "user.name", "Test User")
	runGit(t, repo, "config", "user.email", "test@example.invalid")
	writeFile(t, filepath.Join(repo, "README.md"), "# Sample Repo\n")
	runGit(t, repo, "add", "README.md")
	runGit(t, repo, "commit", "-m", "chore: initial commit")
	return repo
}

func runGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", repo}, args...)...)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func tryGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-C", repo}, args...)...)
	output, _ := command.CombinedOutput()
	return strings.TrimSpace(string(output))
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func eventTexts(result Result) string {
	var builder strings.Builder
	for _, event := range result.Events {
		builder.WriteString(event.Text)
		builder.WriteByte('\n')
	}
	return builder.String()
}

func TestInstallMountsOverlayAndChainsUpstream(t *testing.T) {
	repo := initRepo(t)
	upstream := filepath.Join(repo, ".githooks", "pre-commit")
	writeFile(t, upstream, "#!/usr/bin/env sh\nexit 0\n")
	runGit(t, repo, "add", ".githooks/pre-commit")
	runGit(t, repo, "commit", "-m", "chore: upstream hook")

	result := Install(repo, Options{Agent: "none"})
	if result.ExitCode != 0 {
		t.Fatalf("install failed: %+v", result)
	}
	if !strings.Contains(eventTexts(result), "core.hooksPath") {
		t.Fatalf("events missing hooksPath: %q", eventTexts(result))
	}
	hookPath := filepath.Join(repo, ".git", "dfs-hooks", "pre-commit")
	body, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(body, []byte("\r\n")) {
		t.Fatal("hook contains CRLF")
	}
	text := string(body)
	for _, forbidden := range []string{"__DFS_CLI_BIN__", "__UPSTREAM_HOOK_REL__", "__UPSTREAM_HOOK__"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("hook still contains %s", forbidden)
		}
	}
	if !strings.Contains(text, "# dfs-overlay-hook-version: 4") {
		t.Fatalf("hook missing version 4 marker:\n%s", text)
	}
	if !strings.Contains(text, "check --mode pre-commit") {
		t.Fatalf("hook missing pre-commit call:\n%s", text)
	}
	if !strings.Contains(text, `UPSTREAM_HOOK_REL=".githooks/pre-commit"`) || !strings.Contains(text, `UPSTREAM_HOOK=""`) {
		t.Fatalf("hook should store repo-relative upstream path:\n%s", text)
	}
	if !strings.Contains(text, `git rev-parse --show-toplevel`) {
		t.Fatalf("hook missing runtime toplevel resolution:\n%s", text)
	}
	if got := runGit(t, repo, "config", "--get", "core.hooksPath"); got != ".git/dfs-hooks" {
		t.Fatalf("core.hooksPath = %q", got)
	}
	exclude, err := os.ReadFile(filepath.Join(repo, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(exclude), ".dfs/") || !strings.Contains(string(exclude), ".worktrees/") {
		t.Fatalf("exclude missing private paths: %q", exclude)
	}
	attributes, err := os.ReadFile(filepath.Join(repo, ".git", "info", "attributes"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(attributes), attributesPin) {
		t.Fatalf("attributes missing pin: %q", attributes)
	}
	if _, err := os.Stat(filepath.Join(repo, "scripts")); !os.IsNotExist(err) {
		t.Fatalf("unexpected scripts directory: %v", err)
	}
	if status := runGit(t, repo, "status", "--porcelain"); status != "" {
		t.Fatalf("worktree dirty after install: %q", status)
	}
}

func TestInstallIsIdempotentAndDryRunWritesNothing(t *testing.T) {
	repo := initRepo(t)
	dry := Install(repo, Options{Agent: "none", DryRun: true})
	sawDry := false
	for _, event := range dry.Events {
		if event.Kind == EventDry {
			sawDry = true
		}
	}
	if dry.ExitCode != 0 || !sawDry || !strings.Contains(dry.Raw, "\"Stop\"") {
		t.Fatalf("dry run result = %+v", dry)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-hooks", "pre-commit")); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote hook: %v", err)
	}
	if got := tryGit(t, repo, "config", "--get", "core.hooksPath"); got != "" {
		t.Fatalf("dry run set core.hooksPath = %q", got)
	}
	if !strings.Contains(eventTexts(dry), "would write") {
		t.Fatalf("dry run missing plan note: %q", eventTexts(dry))
	}

	first := Install(repo, Options{Agent: "none"})
	if first.ExitCode != 0 {
		t.Fatalf("first install failed: %+v", first)
	}
	hookPath := filepath.Join(repo, ".git", "dfs-hooks", "pre-commit")
	firstBody, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatal(err)
	}
	second := Install(repo, Options{Agent: "none"})
	if second.ExitCode != 0 {
		t.Fatalf("second install failed: %+v", second)
	}
	secondBody, err := os.ReadFile(hookPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstBody, secondBody) {
		t.Fatal("second install changed the hook bytes")
	}
	text := eventTexts(second)
	if !strings.Contains(text, "already carries all 2 private exclude(s)") {
		t.Fatalf("second install missing idempotent exclude note: %q", text)
	}
	if !strings.Contains(text, "core.hooksPath already .git/dfs-hooks") {
		t.Fatalf("second install missing idempotent hooksPath note: %q", text)
	}
}

func TestInstallChainsAdoptedUpstreamAndForwardsHooks(t *testing.T) {
	repo := initRepo(t)
	hooks := filepath.Join(repo, ".githooks")
	writeFile(t, filepath.Join(hooks, "pre-commit.adopted"), "#!/usr/bin/env sh\nexit 0\n")
	writeFile(t, filepath.Join(hooks, "pre-push"), "#!/usr/bin/env sh\nexit 0\n")
	writeFile(t, filepath.Join(hooks, "pre-commit"), "#!/usr/bin/env sh\n# repo-hook-version: 8\nexit 0\n")

	result := Install(repo, Options{Agent: "none"})
	if result.ExitCode != 0 {
		t.Fatalf("install failed: %+v", result)
	}
	hookBody, err := os.ReadFile(filepath.Join(repo, ".git", "dfs-hooks", "pre-commit"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(hookBody), `UPSTREAM_HOOK_REL=".githooks/pre-commit.adopted"`) {
		t.Fatalf("hook did not chain adopted upstream relatively:\n%s", hookBody)
	}
	if strings.Contains(string(hookBody), "repo-hook-version") {
		t.Fatalf("hook chained dead scaffold:\n%s", hookBody)
	}
	if !strings.Contains(eventTexts(result), "forwarding .githooks/pre-push") {
		t.Fatalf("events missing forward note: %q", eventTexts(result))
	}
	forwarder, err := os.ReadFile(filepath.Join(repo, ".git", "dfs-hooks", "pre-push"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(forwarder), `REPO_TOP="$(git rev-parse --show-toplevel`) ||
		!strings.Contains(string(forwarder), `TARGET="$REPO_TOP/.githooks/pre-push"`) ||
		!strings.Contains(string(forwarder), `exec sh "$TARGET" "$@"`) {
		t.Fatalf("forwarder should resolve active worktree dynamically with sh fallback:\n%s", forwarder)
	}
	if strings.Contains(filepath.ToSlash(string(forwarder)), resolvedPosixPath(hooks)) {
		t.Fatalf("forwarder must not hardcode primary worktree path:\n%s", forwarder)
	}
	if detectUpstream(repo, filepath.Join(repo, ".git")) != resolvedPosixPath(filepath.Join(hooks, "pre-commit.adopted")) {
		t.Fatal("detectUpstream did not prefer adopted over scaffold")
	}
}

func TestInstallSkipsDeadScaffoldUpstream(t *testing.T) {
	repo := initRepo(t)
	hooks := filepath.Join(repo, ".githooks")
	writeFile(t, filepath.Join(hooks, "pre-commit"), "#!/usr/bin/env sh\n# repo-gate-version: 3\nexit 0\n")
	if upstream := detectUpstream(repo, filepath.Join(repo, ".git")); upstream != "" {
		t.Fatalf("upstream = %q", upstream)
	}
}

func TestInstallClaudeStopHookMigrationAndIdempotency(t *testing.T) {
	repo := initRepo(t)
	settings := filepath.Join(repo, ".claude", "settings.json")
	custom := map[string]any{"type": "command", "command": "echo dfs-cli check --mode stop"}
	group := map[string]any{
		"matcher": "",
		"hooks": []any{
			custom,
			map[string]any{"type": "command", "command": legacyStopCommand, "timeout": 9},
		},
	}
	payload := map[string]any{"model": "opus", "hooks": map[string]any{"Stop": []any{group}}}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, settings, string(body))

	dry := Install(repo, Options{Agent: "claude", DryRun: true})
	if dry.ExitCode != 0 {
		t.Fatalf("dry run failed: %+v", dry)
	}
	before, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(body) {
		t.Fatal("dry run modified settings.json")
	}

	result := Install(repo, Options{Agent: "claude"})
	if result.ExitCode != 0 {
		t.Fatalf("install failed: %+v", result)
	}
	updatedRaw, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	var updated map[string]any
	if err := json.Unmarshal(updatedRaw, &updated); err != nil {
		t.Fatal(err)
	}
	if updated["model"] != "opus" {
		t.Fatalf("model lost: %v", updated["model"])
	}
	stopEntries := updated["hooks"].(map[string]any)["Stop"].([]any)
	if len(stopEntries) != 1 {
		t.Fatalf("Stop entries = %v", stopEntries)
	}
	hooks := stopEntries[0].(map[string]any)["hooks"].([]any)
	if len(hooks) != 2 {
		t.Fatalf("hooks = %v", hooks)
	}
	first := hooks[0].(map[string]any)
	if first["command"] != "echo dfs-cli check --mode stop" {
		t.Fatalf("custom command changed: %v", first)
	}
	second := hooks[1].(map[string]any)
	if second["command"] != stopHookCommand || second["timeout"] != float64(9) {
		t.Fatalf("legacy hook not migrated: %v", second)
	}

	firstBytes, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	again := Install(repo, Options{Agent: "claude"})
	if again.ExitCode != 0 {
		t.Fatalf("second install failed: %+v", again)
	}
	secondBytes, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstBytes, secondBytes) {
		t.Fatal("second claude install changed settings bytes")
	}
	if !strings.Contains(eventTexts(again), "Stop hook already wired") {
		t.Fatalf("events missing already wired: %q", eventTexts(again))
	}

	writeFile(t, settings, "{not json")
	broken := Install(repo, Options{Agent: "claude"})
	if broken.ExitCode != 1 || !strings.Contains(broken.Reason, "not valid JSON") {
		t.Fatalf("broken json result = %+v", broken)
	}
	if !strings.Contains(broken.Action, "[NEXT]") && !strings.Contains(broken.Action, "re-run") {
		t.Fatalf("broken json action = %q", broken.Action)
	}
	writeFile(t, settings, "[]")
	notObject := Install(repo, Options{Agent: "claude"})
	if notObject.ExitCode != 1 || !strings.Contains(notObject.Reason, "must contain a JSON object") {
		t.Fatalf("non-object result = %+v", notObject)
	}
}

func TestInstallPiExtensionAndLocalExclude(t *testing.T) {
	repo := initRepo(t)
	extensions := filepath.Join(repo, ".pi", "extensions")
	writeFile(t, filepath.Join(extensions, "custom.ts"), "// custom extension\n")
	runGit(t, repo, "add", ".pi/extensions/custom.ts")
	runGit(t, repo, "commit", "-m", "chore: custom pi extension")
	target := filepath.Join(extensions, "dfs-cli.ts")

	dry := Install(repo, Options{Agent: "pi", DryRun: true})
	if dry.ExitCode != 0 {
		t.Fatalf("dry run failed: %+v", dry)
	}
	if !strings.Contains(eventTexts(dry), "would write Pi extension") {
		t.Fatalf("dry run events = %q", eventTexts(dry))
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote extension: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-hooks", "pre-commit")); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote hook: %v", err)
	}

	result := Install(repo, Options{Agent: "pi"})
	if result.ExitCode != 0 {
		t.Fatalf("install failed: %+v", result)
	}
	body, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(body, []byte(piManagedHeader+"\n")) || bytes.Contains(body, []byte("\r\n")) {
		t.Fatalf("unexpected extension body prefix or line endings")
	}
	if !bytes.Contains(body, []byte("agent_before_settle")) || !bytes.Contains(body, []byte("MAX_RETRIES = 3")) {
		t.Fatalf("extension body content mismatch")
	}
	if _, err := os.Stat(filepath.Join(repo, ".claude")); !os.IsNotExist(err) {
		t.Fatalf("pi install created .claude: %v", err)
	}
	if !git.IsIgnored(repo, piExtension) {
		t.Fatal("pi extension is not locally ignored")
	}
	if git.IsIgnored(repo, ".pi/extensions/custom.ts") {
		t.Fatal("custom extension must stay visible")
	}
	if custom, err := os.ReadFile(filepath.Join(extensions, "custom.ts")); err != nil || string(custom) != "// custom extension\n" {
		t.Fatalf("custom extension changed: %q err=%v", custom, err)
	}
	if status := runGit(t, repo, "status", "--porcelain"); status != "" {
		t.Fatalf("worktree dirty after pi install: %q", status)
	}

	again := Install(repo, Options{Agent: "pi"})
	if again.ExitCode != 0 || !strings.Contains(eventTexts(again), "already wired") {
		t.Fatalf("second pi install = %+v events=%q", again, eventTexts(again))
	}
	if after, err := os.ReadFile(target); err != nil || !bytes.Equal(body, after) {
		t.Fatalf("second pi install changed extension: err=%v", err)
	}
}

func TestInstallPiRefusesUnmanagedExtensionWithoutMountingHook(t *testing.T) {
	repo := initRepo(t)
	target := filepath.Join(repo, ".pi", "extensions", "dfs-cli.ts")
	writeFile(t, target, "// my extension")

	result := Install(repo, Options{Agent: "pi"})
	if result.ExitCode != 1 || !strings.Contains(result.Reason, "will not overwrite") {
		t.Fatalf("unmanaged result = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-hooks", "pre-commit")); !os.IsNotExist(err) {
		t.Fatalf("unmanaged refusal still mounted hook: %v", err)
	}
	if body, err := os.ReadFile(target); err != nil || string(body) != "// my extension" {
		t.Fatalf("extension was modified: %q err=%v", body, err)
	}
}

func TestInstallPrintOnlyAndOutsideGit(t *testing.T) {
	repo := initRepo(t)
	printed := Install(repo, Options{Agent: "none", PrintOnly: true})
	if printed.ExitCode != 0 || printed.Raw != stopHookSnippet {
		t.Fatalf("print result = %+v", printed)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(printed.Raw), &payload); err != nil {
		t.Fatalf("print snippet is not JSON: %v", err)
	}
	piPrinted := Install(repo, Options{Agent: "pi", PrintOnly: true})
	if piPrinted.ExitCode != 0 || !strings.HasPrefix(piPrinted.Raw, piManagedHeader) {
		t.Fatalf("pi print result prefix = %q", piPrinted.Raw[:30])
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-hooks", "pre-commit")); !os.IsNotExist(err) {
		t.Fatalf("print wrote hook: %v", err)
	}

	plain := t.TempDir()
	outside := Install(plain, Options{Agent: "none"})
	if outside.ExitCode != 1 || !strings.Contains(outside.Reason, "not a Git repository") {
		t.Fatalf("outside git result = %+v", outside)
	}
}

func TestRenderHookAndFallbackCLIBin(t *testing.T) {
	rendered := string(renderHook([]byte("bin=__DFS_CLI_BIN__\r\nrel=__UPSTREAM_HOOK_REL__\r\nup=__UPSTREAM_HOOK__\r\n"), ".githooks/pre-commit", "", "/bin/dfs-cli"))
	if rendered != "bin=/bin/dfs-cli\nrel=.githooks/pre-commit\nup=\n" {
		t.Fatalf("rendered = %q", rendered)
	}
	renderedAbs := string(renderHook([]byte("rel=__UPSTREAM_HOOK_REL__\nup=__UPSTREAM_HOOK__\n"), "", "/external/pre-commit", "/bin/dfs-cli"))
	if renderedAbs != "rel=\nup=/external/pre-commit\n" {
		t.Fatalf("renderedAbs = %q", renderedAbs)
	}
	t.Setenv("PATH", "")
	if got := resolveCLIBin(); got != "dfs-cli" {
		t.Fatalf("fallback cli bin = %q", got)
	}
}

func TestInstallBlocksWhenHooksPathWriteFails(t *testing.T) {
	repo := initRepo(t)
	lock := filepath.Join(repo, ".git", "config.lock")
	writeFile(t, lock, "")

	locked := Install(repo, Options{Agent: "none"})
	if locked.ExitCode != 1 {
		t.Fatalf("locked install = %+v", locked)
	}
	if !strings.Contains(locked.Reason, "core.hooksPath") {
		t.Fatalf("locked reason missing core.hooksPath: %q", locked.Reason)
	}
	if strings.Contains(eventTexts(locked), "core.hooksPath:") {
		t.Fatalf("locked install reported success: %q", eventTexts(locked))
	}
	if got := tryGit(t, repo, "config", "--get", "core.hooksPath"); got != "" {
		t.Fatalf("core.hooksPath changed under lock: %q", got)
	}

	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	retry := Install(repo, Options{Agent: "none"})
	if retry.ExitCode != 0 {
		t.Fatalf("retry after unlock failed: %+v", retry)
	}
	if got := runGit(t, repo, "config", "--get", "core.hooksPath"); got != ".git/dfs-hooks" {
		t.Fatalf("core.hooksPath after unlock = %q", got)
	}
}

func TestInstallSubdirTargetAndPiRootReset(t *testing.T) {
	repo := initRepo(t)
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	result := Install(sub, Options{Agent: "none"})
	if result.ExitCode != 0 {
		t.Fatalf("subdir install failed: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(repo, ".git", "dfs-hooks", "pre-commit")); err != nil {
		t.Fatalf("subdir install did not mount git-dir hook: %v", err)
	}
	if got := runGit(t, repo, "config", "--get", "core.hooksPath"); !filepath.IsAbs(got) {
		t.Fatalf("subdir target hooksPath should be absolute, got %q", got)
	}
}
