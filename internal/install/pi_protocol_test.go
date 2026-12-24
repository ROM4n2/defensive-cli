package install

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const piTemplateDriverSource = `import factory from './pi-stop.ts';
import fs from 'node:fs';

const specs = JSON.parse(fs.readFileSync(process.argv[2], 'utf8'));
const prefix = '[DFS-PI] ';
const results = [];
for (const spec of specs) {
  const handlers = {};
  const execCalls = [];
  const notifications = [];
  const queue = [...(spec.execQueue || [])];
  factory({
    on: (name, fn) => { handlers[name] = fn; },
    exec: async (cmd, args, opts) => {
      execCalls.push({ cmd, args, cwd: opts?.cwd, timeout: opts?.timeout, maxBuffer: opts?.maxBuffer });
      const item = queue.length ? (queue.length > 1 ? queue.shift() : queue[0]) : {};
      if (item.throws) throw new Error('simulated spawn failure');
      return {
        code: item.code ?? 0, killed: item.killed ?? false,
        truncated: item.truncated ?? false,
        stdout: item.stdout ?? '', stderr: item.stderr ?? '',
      };
    },
  });
  let written = '';
  const origWrite = process.stderr.write.bind(process.stderr);
  process.stderr.write = (chunk) => { written += String(chunk); return true; };
  const ctx = {
    cwd: 'C:/fixture', mode: spec.mode || 'json', hasUI: !!spec.hasUI,
    ui: { notify: (msg, level) => notifications.push({ msg, level }) },
  };
  const continuations = [];
  for (let cycle = 0; cycle < (spec.cycles || 1); cycle++) {
    if (!spec.skipBefore) {
      for (let i = 0; i < 10; i++) {
        const res = await handlers.agent_before_settle({ outcome: spec.outcome ?? 'completed', entries: [] }, ctx);
        if (res && Array.isArray(res.entries)) {
          for (const e of res.entries) if (e.customType === 'dfs-stop') continuations.push(String(e.content));
        }
        if (!res || !res.continue) break;
      }
    }
    await handlers.agent_settled({ aborted: !!spec.aborted }, ctx);
  }
  process.stderr.write = origWrite;
  const verdicts = written.split('\n').filter((l) => l.startsWith(prefix)).map((l) => JSON.parse(l.slice(prefix.length)));
  results.push({ hasUI: !!spec.hasUI, execCalls, notifications, continuations, verdicts });
}
process.stdout.write(JSON.stringify(results));
`

type piExecCall struct {
	Cmd       string   `json:"cmd"`
	Args      []string `json:"args"`
	Cwd       string   `json:"cwd"`
	Timeout   int      `json:"timeout"`
	MaxBuffer int      `json:"maxBuffer"`
}

type piSimResult struct {
	HasUI         bool                `json:"hasUI"`
	ExecCalls     []piExecCall        `json:"execCalls"`
	Notifications []map[string]string `json:"notifications"`
	Continuations []string            `json:"continuations"`
	Verdicts      []map[string]any    `json:"verdicts"`
}

type piSimCase struct {
	name           string
	queue          []map[string]any
	extra          map[string]any
	wantKind       string
	wantExec       int
	wantCont       int
	wantTree       string
	wantRetry      bool
	wantUILevel    string
	wantReasonPart string
	wantCount      int
}

func jsonLine(v any) string {
	body, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(body)
}

func piExecOK(stdout string) map[string]any {
	return map[string]any{"code": 0, "stdout": stdout, "stderr": ""}
}

func TestPiTemplateStrictProtocolMatrix(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node runtime required for Pi template protocol test: %v", err)
	}
	tree := strings.Repeat("a", 40)
	tree64 := strings.Repeat("b", 64)
	pass := func(hash string) string {
		return jsonLine(map[string]any{"schema": "dfs-stop/1", "status": "pass", "basis": "receipt", "tree_hash": hash})
	}
	clean := jsonLine(map[string]any{"schema": "dfs-stop/1", "status": "clean"})
	blocked := func(retry bool) string {
		return jsonLine(map[string]any{"schema": "dfs-stop/1", "status": "blocked", "reason": "[BLOCK] dirty\n[NEXT] run dfs-cli run", "retry": retry})
	}
	one := func(s string) []map[string]any { return []map[string]any{piExecOK(s)} }

	cases := []piSimCase{
		{name: "pass-40", queue: one(pass(tree)), wantKind: "pass", wantExec: 1, wantTree: tree},
		{name: "pass-64-sha256", queue: one(pass(tree64)), wantKind: "pass", wantExec: 1, wantTree: tree64},
		{name: "clean-no-ui", queue: one(clean), wantKind: "clean", wantExec: 1},
		{name: "clean-with-ui-info", queue: one(clean), extra: map[string]any{"hasUI": true}, wantKind: "clean", wantExec: 1, wantUILevel: "info"},
		{name: "blocked-retry-false", queue: one(blocked(false)), wantKind: "blocked", wantExec: 1, wantRetry: false},
		{name: "blocked-retry-true-then-clean", queue: []map[string]any{piExecOK(blocked(true)), piExecOK(clean)}, wantKind: "clean", wantExec: 2, wantCont: 1},
		{name: "blocked-extension-cap-3", queue: one(blocked(true)), extra: map[string]any{"hasUI": true}, wantKind: "blocked", wantExec: 4, wantCont: 3, wantRetry: true, wantUILevel: "warning"},
		{name: "unavailable-from-gate", queue: one(jsonLine(map[string]any{"schema": "dfs-stop/1", "status": "unavailable", "reason": "config broken"})), wantKind: "unavailable", wantExec: 1},

		// Protocol and field rejections: every one must become unavailable, never pass or retry.
		{name: "empty-stdout", queue: one(""), wantKind: "unavailable", wantExec: 1},
		{name: "whitespace-stdout", queue: one(" \n\t "), wantKind: "unavailable", wantExec: 1},
		{name: "truncated-json", queue: one(`{"schema":"dfs-stop/1","status":"clean"`), wantKind: "unavailable", wantExec: 1},
		{name: "multiple-json-lines", queue: one(clean + "\n" + clean), wantKind: "unavailable", wantExec: 1},
		{name: "unknown-schema", queue: one(`{"schema":"dfs-stop/2","status":"clean"}`), wantKind: "unavailable", wantExec: 1},
		{name: "missing-schema", queue: one(`{"status":"clean"}`), wantKind: "unavailable", wantExec: 1},
		{name: "unknown-status", queue: one(`{"schema":"dfs-stop/1","status":"verified"}`), wantKind: "unavailable", wantExec: 1},
		{name: "pass-missing-tree", queue: one(`{"schema":"dfs-stop/1","status":"pass","basis":"receipt"}`), wantKind: "unavailable", wantExec: 1},
		{name: "pass-short-tree", queue: one(`{"schema":"dfs-stop/1","status":"pass","basis":"receipt","tree_hash":"abc123"}`), wantKind: "unavailable", wantExec: 1},
		{name: "pass-nonhex-tree", queue: one(pass(strings.Repeat("z", 40))), wantKind: "unavailable", wantExec: 1},
		{name: "pass-wrong-basis", queue: one(`{"schema":"dfs-stop/1","status":"pass","basis":"clean","tree_hash":"` + tree + `"}`), wantKind: "unavailable", wantExec: 1},
		{name: "pass-with-retry", queue: one(`{"schema":"dfs-stop/1","status":"pass","basis":"receipt","tree_hash":"` + tree + `","retry":true}`), wantKind: "unavailable", wantExec: 1},
		{name: "pass-unknown-field", queue: one(`{"schema":"dfs-stop/1","status":"pass","basis":"receipt","tree_hash":"` + tree + `","foo":1}`), wantKind: "unavailable", wantExec: 1},
		{name: "clean-with-tree", queue: one(`{"schema":"dfs-stop/1","status":"clean","tree_hash":"` + tree + `"}`), wantKind: "unavailable", wantExec: 1},
		{name: "clean-with-reason", queue: one(`{"schema":"dfs-stop/1","status":"clean","reason":"x"}`), wantKind: "unavailable", wantExec: 1},
		{name: "blocked-missing-retry", queue: one(`{"schema":"dfs-stop/1","status":"blocked","reason":"r"}`), wantKind: "unavailable", wantExec: 1},
		{name: "blocked-string-retry", queue: one(`{"schema":"dfs-stop/1","status":"blocked","reason":"r","retry":"true"}`), wantKind: "unavailable", wantExec: 1},
		{name: "blocked-blank-reason", queue: one(`{"schema":"dfs-stop/1","status":"blocked","reason":"  ","retry":true}`), wantKind: "unavailable", wantExec: 1},
		{name: "blocked-extra-basis", queue: one(`{"schema":"dfs-stop/1","status":"blocked","reason":"r","retry":false,"basis":"receipt"}`), wantKind: "unavailable", wantExec: 1},
		{name: "unavailable-empty-reason", queue: one(`{"schema":"dfs-stop/1","status":"unavailable","reason":" "}`), wantKind: "unavailable", wantExec: 1},
		{name: "unavailable-extra-retry", queue: one(`{"schema":"dfs-stop/1","status":"unavailable","reason":"r","retry":false}`), wantKind: "unavailable", wantExec: 1},
		{name: "json-null", queue: one("null"), wantKind: "unavailable", wantExec: 1},
		{name: "json-array", queue: one("[]"), wantKind: "unavailable", wantExec: 1},
		{name: "pass-but-exit-1", queue: []map[string]any{{"code": 1, "stdout": pass(tree)}}, wantKind: "unavailable", wantExec: 1},
		{name: "pass-but-stderr", queue: []map[string]any{{"code": 0, "stdout": pass(tree), "stderr": "warning\n"}}, wantKind: "unavailable", wantExec: 1},
		{name: "killed-guard", queue: []map[string]any{{"code": 0, "killed": true, "stdout": pass(tree)}}, wantKind: "unavailable", wantExec: 1},
		{name: "truncated-buffer", queue: []map[string]any{{"code": 0, "truncated": true, "stdout": pass(tree)}}, wantKind: "unavailable", wantExec: 1},
		{name: "spawn-throw", queue: []map[string]any{{"throws": true}}, wantKind: "unavailable", wantExec: 1},
		{name: "legacy-cli-rejects-pi-hook", queue: []map[string]any{{"code": 1, "stderr": "[BLOCK] bad usage: unrecognized arguments: --pi-hook\n[NEXT] run --help\n"}}, wantKind: "unavailable", wantExec: 1, wantReasonPart: "install --agent pi"},
		{name: "python-cli-rejects-pi-hook-exit2", queue: []map[string]any{{"code": 2, "stderr": "usage: dfs-cli\ndfs-cli: error: unrecognized arguments: --pi-hook\n"}}, wantKind: "unavailable", wantExec: 1, wantReasonPart: "install --agent pi"},
		{name: "pass-with-whitespace-stderr", queue: []map[string]any{{"code": 0, "stdout": pass(tree), "stderr": " \n"}}, wantKind: "unavailable", wantExec: 1},
		{name: "non-completed-outcome", extra: map[string]any{"outcome": "other"}, wantKind: "unavailable", wantExec: 0},
		{name: "aborted-after-pass-overrides-to-unavailable", queue: one(pass(tree)), extra: map[string]any{"aborted": true}, wantKind: "unavailable", wantExec: 1, wantReasonPart: "aborted"},
		{name: "pass-with-ui-no-notify", queue: one(pass(tree)), extra: map[string]any{"hasUI": true}, wantKind: "pass", wantExec: 1, wantTree: tree},
		{name: "tui-mode-silent-stderr", queue: one(clean), extra: map[string]any{"mode": "tui", "hasUI": true}, wantKind: "none", wantExec: 1, wantUILevel: "info"},
		{name: "tui-no-ui-clean", queue: one(clean), extra: map[string]any{"mode": "tui"}, wantKind: "none", wantExec: 1},
		{name: "two-cycle-retry-reset", queue: one(blocked(true)), extra: map[string]any{"cycles": 2}, wantKind: "blocked", wantExec: 8, wantCont: 6, wantRetry: true, wantCount: 2},
	}

	specs := make([]map[string]any, 0, len(cases))
	for _, c := range cases {
		spec := map[string]any{"execQueue": c.queue}
		for k, v := range c.extra {
			spec[k] = v
		}
		specs = append(specs, spec)
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "pi-stop.ts"), string(piExtensionBody()))
	writeFile(t, filepath.Join(dir, "driver.mjs"), piTemplateDriverSource)
	body, _ := json.Marshal(specs)
	writeFile(t, filepath.Join(dir, "cases.json"), string(body))
	cmd := exec.Command(node, filepath.Join(dir, "driver.mjs"), filepath.Join(dir, "cases.json"))
	cmd.Dir = dir
	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		t.Fatalf("node driver failed: %v\n%s", runErr, out)
	}
	var results []piSimResult
	if err := json.Unmarshal(out, &results); err != nil || len(results) != len(cases) {
		t.Fatalf("driver output count=%d err=%v out=%s", len(results), err, out)
	}
	for i, c := range cases {
		r := results[i]
		hasUI, _ := c.extra["hasUI"].(bool)
		if !hasUI && len(r.Notifications) != 0 {
			t.Fatalf("%s: hasUI=false must not notify, got %v", c.name, r.Notifications)
		}
		if len(r.ExecCalls) != c.wantExec {
			t.Fatalf("%s: exec calls = %d, want %d", c.name, len(r.ExecCalls), c.wantExec)
		}
		for _, call := range r.ExecCalls {
			if call.Cmd != "dfs-cli" || call.Cwd != "C:/fixture" ||
				!reflect.DeepEqual(call.Args, []string{"check", "--mode", "stop", "--pi-hook"}) ||
				call.Timeout != 10000 || call.MaxBuffer != 16384 {
				t.Fatalf("%s: unexpected exec call %+v", c.name, call)
			}
		}
		if len(r.Continuations) != c.wantCont {
			t.Fatalf("%s: continuations = %v, want count %d", c.name, r.Continuations, c.wantCont)
		}
		for _, content := range r.Continuations {
			if strings.TrimSpace(content) == "" {
				t.Fatalf("%s: empty continuation content", c.name)
			}
		}
		if c.wantUILevel != "" {
			if len(r.Notifications) == 0 || r.Notifications[len(r.Notifications)-1]["level"] != c.wantUILevel {
				t.Fatalf("%s: notifications = %v, want last level %s", c.name, r.Notifications, c.wantUILevel)
			}
			if c.wantUILevel == "info" && !strings.Contains(r.Notifications[len(r.Notifications)-1]["msg"], "无需 Stop 验证") {
				t.Fatalf("%s: clean info message = %v", c.name, r.Notifications)
			}
		}
		wantCount := c.wantCount
		if wantCount == 0 {
			wantCount = 1
		}
		if c.wantKind == "none" {
			if len(r.Verdicts) != 0 {
				t.Fatalf("%s: expected no [DFS-PI] stderr in tui, got %v", c.name, r.Verdicts)
			}
			continue
		}
		if len(r.Verdicts) != wantCount {
			t.Fatalf("%s: verdict count = %d, want %d (%v)", c.name, len(r.Verdicts), wantCount, r.Verdicts)
		}
		for _, verdict := range r.Verdicts {
			switch c.wantKind {
			case "pass":
				want := map[string]any{"status": "pass", "basis": "receipt", "tree_hash": c.wantTree}
				if !reflect.DeepEqual(verdict, want) || len(r.Notifications) != 0 {
					t.Fatalf("%s: pass verdict=%v notifications=%v", c.name, verdict, r.Notifications)
				}
			case "clean":
				if want := map[string]any{"status": "clean"}; !reflect.DeepEqual(verdict, want) {
					t.Fatalf("%s: verdict = %v, want %v", c.name, verdict, want)
				}
			case "blocked":
				want := map[string]any{
					"status": "blocked", "retry": c.wantRetry,
					"reason": "[BLOCK] dirty\n[NEXT] run dfs-cli run",
				}
				if !reflect.DeepEqual(verdict, want) {
					t.Fatalf("%s: verdict = %v, want %v", c.name, verdict, want)
				}
			case "unavailable":
				reason, ok := verdict["reason"].(string)
				if len(verdict) != 2 || verdict["status"] != "unavailable" || !ok || strings.TrimSpace(reason) == "" {
					t.Fatalf("%s: want exact unavailable, got %v", c.name, verdict)
				}
				if c.wantReasonPart != "" && !strings.Contains(reason, c.wantReasonPart) {
					t.Fatalf("%s: reason = %q, missing %q", c.name, reason, c.wantReasonPart)
				}
			}
		}
	}
}

func TestInstallPiRefreshesManagedExtensionToPiHook(t *testing.T) {
	repo := initRepo(t)
	target := filepath.Join(repo, ".pi", "extensions", "dfs-cli.ts")
	legacyManaged := piManagedHeader + "\n// legacy adapter\n// [\"check\",\"--mode\",\"stop\",\"--claude-hook\"]\n"
	writeFile(t, target, legacyManaged)

	res := Install(repo, Options{Agent: "pi"})
	if res.ExitCode != 0 {
		t.Fatalf("install failed: %+v", res)
	}
	body, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != string(piExtensionBody()) {
		t.Fatal("managed legacy extension was not refreshed to current body")
	}
	text := string(body)
	if !strings.Contains(text, "--pi-hook") || !strings.Contains(text, "dfs-stop/1") || strings.Contains(text, "--claude-hook") {
		t.Fatalf("refreshed template protocol flags wrong")
	}
}
