package leak

import "testing"

func TestAllowlistPathGlobAndLineRegex(t *testing.T) {
	allowlist, err := ParseAllowlist([]byte("# comment\npath:custom_allow/*\nALLOW_TOKEN_LINE\n"), ".dfs/leak-allowlist")
	if err != nil {
		t.Fatalf("ParseAllowlist: %v", err)
	}
	if !allowlist.PathExempt("custom_allow/data.txt") {
		t.Fatalf("path glob did not exempt nested path")
	}
	if allowlist.PathExempt("other/data.txt") {
		t.Fatalf("unrelated path should not be exempt")
	}
	if !allowlist.LineExempt("x = 1  # ALLOW_TOKEN_LINE") {
		t.Fatalf("line regex did not exempt")
	}
}

func TestFixtureExemptionAppliesAnywhere(t *testing.T) {
	allowlist := DefaultAllowlist()
	for _, rel := range []string{"tests/fixtures/sample.txt", "pkg/tests/fixtures/a.txt", "testdata/a.txt"} {
		if !allowlist.PathExempt(rel) {
			t.Fatalf("%s should be exempt", rel)
		}
	}
	if allowlist.PathExempt("src/sample.txt") {
		t.Fatalf("src file should not be exempt")
	}
}

func TestScanTextLineOrderAndLabels(t *testing.T) {
	allowlist := DefaultAllowlist()
	extra, err := CompileExtraPatterns([]string{"INTERNAL-[0-9]{4}"})
	if err != nil {
		t.Fatalf("CompileExtraPatterns: %v", err)
	}
	tag, label, ok := scanTextLine("TOKEN = 'sk-"+ "AAAAAAAAAAAAAAAAAAAAAAAAAAAA"+ "'", allowlist, nil)
	if !ok || tag != "LINE" || label != "OpenAI/Anthropic key" {
		t.Fatalf("secret scan = %q %q %v", tag, label, ok)
	}
	tag, label, ok = scanTextLine("id INTERNAL-1234", allowlist, extra)
	if !ok || tag != "CUSTOM" || label != "repository rule 'INTERNAL-[0-9]{4}' matched 'INTERNAL-1234'" {
		t.Fatalf("custom scan = %q %q %v", tag, label, ok)
	}
	if _, _, ok = scanTextLine("TOKEN = 1  # dfs-leak-ignore", allowlist, nil); ok {
		t.Fatalf("pragma should exempt")
	}
}

func TestMagicsAndHostPath(t *testing.T) {
	if got := detectMagicHeaderRaw("cache.dat", []byte("\xfe\xed\xfe\xed1234")); got != "Java KeyStore (magic 0xFEEDFEED)" {
		t.Fatalf("magic = %q", got)
	}
	tag, _, ok := scanTextLine("Legacy D:/Code/legacy/file.py", DefaultAllowlist(), nil) // git:allow-abs-path
	if !ok || tag != "ABS_PATH" {
		t.Fatalf("host path = %q %v", tag, ok)
	}
	if _, _, ok := scanTextLine("prefixaC:/Code/x", DefaultAllowlist(), nil); ok {
		t.Fatalf("lookbehind guard failed")
	}
}
