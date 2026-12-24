package structure

import (
	"strings"
	"testing"
)

func TestAnalyzeSourcesRulesAndGraph(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Values["max_function_lines"] = 4
	cfg.Values["max_nesting"] = 1
	cfg.Values["max_methods"] = 1
	cfg.Values["max_fanout"] = 1
	cfg.Values["max_dup_lines"] = 2
	cfg.Values["require_test_for_src"] = 1
	cfg.Values["max_dead_exports"] = 0
	sources := map[string]string{
		"pkg/a.py": "from . import b\nimport pkg.c\n\n" +
			"def long_one(x):\n    if x:\n        if x:\n            pass\n    return 1\n\n" +
			"def stub():\n    pass\n\n" +
			"def test_empty():\n    '''doc'''\n\n" +
			"class Many:\n    def a(self): ...\n    def b(self):\n        raise NotImplementedError\n\n" +
			"def dup_one(a):\n    x = a + 1\n    return x\n",
		"pkg/b.py": "from . import c\n\n" +
			"def dup_two(z):\n    y = z + 1\n    return y\n",
		"pkg/c.py": "from . import b\n",
		"pkg/broken.py": "def broken(:\n",
		"src/missing.py": "# TODO later\n# rest of the code is omitted\ndef lonely():\n    return 1\n",
		"tests/test_other.py": "def test_ok():\n    assert 1\n",
	}
	findings, count, skipped := AnalyzeSources(sources, cfg, false)
	if count != 5 {
		t.Fatalf("count = %d, want 5", count)
	}
	if len(skipped) != 1 || skipped[0] != "pkg/broken.py:1" {
		t.Fatalf("skipped = %v", skipped)
	}
	text := strings.Join(FindStrings(findings), "\n")
	for _, want := range []string{
		"[FANOUT] pkg/a.py: imports 2 internal modules (> 1)",
		"[FUNC_LEN] pkg/a.py:4: long_one() is 5 lines (> 4)",
		"[NEST] pkg/a.py:4: long_one() nests 2 levels (> 1)",
		"[STUB] pkg/a.py:10: stub(): body is only `pass`",
		"[VACUOUS_TEST] pkg/a.py:13: test_empty(): empty body (docstring only)",
		"[CLASS] pkg/a.py:16: Many has 2 methods (> 1)",
		"[STUB] pkg/a.py:17: Many.a(): body is only `...`",
		"[STUB] pkg/a.py:18: Many.b(): raises NotImplementedError outside an abstract method",
		"[CYCLE] import cycle among 2 modules: pkg/b.py <-> pkg/c.py",
		"[DUP] pkg/b.py:3: function body duplicates pkg/a.py:21",
		"[DEAD] pkg/a.py:21: 'dup_one' is never referenced",
		"[TEST_GAP] src/missing.py: no test file",
		"[STUB] src/missing.py:1: placeholder marker: # TODO later",
		"[STUB] src/missing.py:2: elision marker (context-truncated generation)",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in findings:\n%s", want, text)
		}
	}
}

func TestAnalyzeSourcesCycleEdgesAndTolerance(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Values["max_cycle_length"] = 0
	sources := map[string]string{
		"pkg/__init__.py": "",
		"pkg/a.py":        "from . import b\n",
		"pkg/b.py":        "from . import a\n",
	}
	findings, _, _ := AnalyzeSources(sources, cfg, true)
	edges := FindStrings(findings)
	if len(edges) != 2 || !strings.Contains(edges[0], "(cyclic import)") ||
		!strings.Contains(edges[1], "(cyclic import)") {
		t.Fatalf("edges = %v", edges)
	}
	cfg.Values["allowed_cycle"] = 1
	kept, report := ApplyTolerance(edges, cfg)
	if len(kept) != 1 {
		t.Fatalf("kept = %v", kept)
	}
	if report["[CYCLE]"] != [2]int{1, 2} {
		t.Fatalf("report = %v", report)
	}
	if !strings.Contains(ToleranceTail(report), "(baseline tolerated: [CYCLE] 1/2)") {
		t.Fatalf("tail = %q", ToleranceTail(report))
	}
	if FormatSkipped(edges) != "['" + edges[0] + "', '" + edges[1] + "']" {
		t.Fatalf("FormatSkipped = %q", FormatSkipped(edges))
	}
}

func TestBaselinePayloadCountsAndSyntaxDifference(t *testing.T) {
	if _, problem := ParseSource([]byte("if True:\n # comment only\n")); problem == nil || problem.Line != 2 {
		t.Fatalf("empty suite line = %+v", problem)
	}
	cfg := DefaultConfig()
	counts := map[string]int{"allowed_cycle": 3, "allowed_stub": 2}
	payload, err := BaselinePayload(cfg, counts, "abc1234")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseConfig(payload)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Values["allowed_cycle"] != 3 || parsed.Values["allowed_stub"] != 2 {
		t.Fatalf("parsed = %v", parsed.Values)
	}
	text := string(payload)
	if !strings.Contains(text, `"measured_at_commit": "abc1234"`) ||
		!strings.Contains(text, "Self-measured by --emit-baseline") {
		t.Fatalf("payload = %s", text)
	}
}
