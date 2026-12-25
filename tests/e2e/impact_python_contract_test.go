package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func seedPythonE2ERepo(t *testing.T) (string, string) {
	t.Helper()
	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "main")
	runGit(t, repo, "config", "user.name", "E2E")
	runGit(t, repo, "config", "user.email", "e2e@example.com")

	stubDir := t.TempDir()
	modePath := filepath.Join(stubDir, "mode.txt")
	stubPath := writeE2EPytestStub(t, stubDir, modePath)

	writeFile(t, filepath.Join(repo, "pyproject.toml"), "[tool.pytest.ini_options]\ntestpaths = [\"tests\"]\n")
	writeFile(t, filepath.Join(repo, "src/app/__init__.py"), "")
	writeFile(t, filepath.Join(repo, "src/app/math.py"), "def add(a, b):\n    return a + b\n")
	writeFile(t, filepath.Join(repo, "src/app/text.py"), "def upper(s):\n    return s.upper()\n")
	writeFile(t, filepath.Join(repo, "tests/sub/conftest.py"), "VAL = 1\n")
	writeFile(t, filepath.Join(repo, "tests/sub/test_math.py"), "from app.math import add\ndef test_add():\n    assert add(1, 2) == 3\n")
	writeFile(t, filepath.Join(repo, "tests/test_text.py"), "from app.text import upper\ndef test_u():\n    assert upper('a') == 'A'\n")
	writeFile(t, filepath.Join(repo, "tests/test_a.py"), "def test_a():\n    assert True\n")
	writeFile(t, filepath.Join(repo, "tests/test_b.py"), "def test_b():\n    assert True\n")

	cfg := fmt.Sprintf(`[tests]
command = [%q, "-q"]

[tests.impact]
enabled = true
adapter = "pytest"
max_affected_ratio = 0.6

[tests.cache]
max_full_entries = 8
`, filepath.ToSlash(stubPath))
	writeFile(t, filepath.Join(repo, ".dfs.toml"), cfg)

	runGit(t, repo, "add", "-A")
	runGit(t, repo, "commit", "-qm", "seed python e2e repo")
	return repo, modePath
}

func writeE2EPytestStub(t *testing.T, dir, modePath string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		psPath := filepath.Join(dir, "pytest.ps1")
		script := strings.ReplaceAll(`$argsList = $args
if ($argsList -contains '--version') {
  Write-Output 'pytest 8.3.3'
  exit 0
}
$mode = ''
if (Test-Path '__MODE_PATH__') { $mode = (Get-Content -Raw '__MODE_PATH__').Trim() }
$xmlPath = ''
$targets = @()
foreach ($a in $argsList) {
  if ($a.StartsWith('--junitxml=')) { $xmlPath = $a.Substring(11) }
  elseif (-not $a.StartsWith('-')) { $targets += $a }
}
if ($mode -eq 'exit5') {
  Write-Output 'no tests ran in 0.01s'
  exit 5
}
if ($mode -eq 'fail') {
  Write-Output '1 failed'
  exit 1
}
if ($targets.Count -eq 0) { $targets = @('tests/sub/test_math.py', 'tests/test_text.py', 'tests/test_a.py', 'tests/test_b.py') }
if ($xmlPath -and $mode -ne 'noxml') {
  $cases = ''
  foreach ($tgt in $targets) {
    $norm = $tgt.Replace('\', '/')
    $cls = $norm.Substring(0, $norm.Length - 3).Replace('/', '.')
    if ($mode -eq 'skipped') {
      $cases += "<testcase classname=Q$clsQ name=Qtest_sQ file=Q$normQ><skipped /></testcase>"
    } else {
      $cases += "<testcase classname=Q$clsQ name=Qtest_okQ file=Q$normQ />"
    }
  }
  $xml = "<?xml version=Q1.0Q encoding=Qutf-8Q?><testsuite name=QpytestQ errors=Q0Q failures=Q0Q skipped=Q0Q tests=Q$($targets.Count)Q>$cases</testsuite>"
  [System.IO.File]::WriteAllText($xmlPath, $xml)
}
Write-Output "$($targets.Count) passed in 0.01s"
exit 0
`, "Q", "`\"")
		script = strings.ReplaceAll(script, "__MODE_PATH__", strings.ReplaceAll(modePath, "'", "''"))
		writeFile(t, psPath, script)
		cmdPath := filepath.Join(dir, "pytest.cmd")
		writeFile(t, cmdPath, "@echo off\npowershell -NoProfile -ExecutionPolicy Bypass -File \""+psPath+"\" %*\n")
		return cmdPath
	}
	shPath := filepath.Join(dir, "pytest")
	script := `#!/bin/sh
for a in "$@"; do
  if [ "$a" = "--version" ]; then echo "pytest 8.3.3"; exit 0; fi
done
mode=""
if [ -f "__MODE_PATH__" ]; then mode=$(tr -d '\r\n' < "__MODE_PATH__"); fi
xml=""
targets=""
for a in "$@"; do
  case "$a" in
    --junitxml=*) xml="${a#--junitxml=}" ;;
    -*) ;;
    *) targets="$targets $a" ;;
  esac
done
if [ "$mode" = "exit5" ]; then echo "no tests ran in 0.01s"; exit 5; fi
if [ "$mode" = "fail" ]; then echo "1 failed"; exit 1; fi
if [ -z "$targets" ]; then targets="tests/sub/test_math.py tests/test_text.py tests/test_a.py tests/test_b.py"; fi
count=0
cases=""
for tgt in $targets; do
  count=$((count+1))
  cls=$(echo "$tgt" | sed 's/\.py$//; s/\//./g')
  if [ "$mode" = "skipped" ]; then
    cases="$cases<testcase classname=\"$cls\" name=\"test_s\" file=\"$tgt\"><skipped /></testcase>"
  else
    cases="$cases<testcase classname=\"$cls\" name=\"test_ok\" file=\"$tgt\" />"
  fi
done
if [ -n "$xml" ] && [ "$mode" != "noxml" ]; then
  printf '<?xml version="1.0" encoding="utf-8"?><testsuite name="pytest" errors="0" failures="0" skipped="0" tests="%d">%s</testsuite>' "$count" "$cases" > "$xml"
fi
echo "$count passed in 0.01s"
exit 0
`
	script = strings.ReplaceAll(script, "__MODE_PATH__", modePath)
	writeFile(t, shPath, script)
	if err := os.Chmod(shPath, 0o755); err != nil {
		t.Fatal(err)
	}
	return shPath
}

func TestImpactPythonE2ELifecycleAndSafeguards(t *testing.T) {
	repo, modePath := seedPythonE2ERepo(t)
	gitDir := strings.TrimSpace(runGit(t, repo, "rev-parse", "--absolute-git-dir").Stdout)
	setMode := func(mode string) {
		t.Helper()
		writeFile(t, modePath, mode)
	}

	// 1. Cold full run establishes pytest baseline.
	cold := runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(cold.Stdout, "[NOTE] impact fallback to full suite:") || !strings.Contains(cold.Stdout, "verified: all @ tree ") {
		t.Fatalf("unexpected cold python output:\n%s", cold.Stdout)
	}

	// 2. Edit src/app/math.py -> selects tests/sub/test_math.py (impact:1/4, source=executed).
	writeFile(t, filepath.Join(repo, "src/app/math.py"), "def add(a, b):\n    return a + b + 0\n")
	imp := runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(imp.Stdout, "verified: impact:1/4 @ tree ") || !strings.Contains(imp.Stdout, "source=executed") {
		t.Fatalf("unexpected python impact output:\n%s", imp.Stdout)
	}
	// Stop accepts impact receipt.
	runCLI(t, repo, 0, []string{"check", "--mode", "stop"}, withUnset(unsetCIEnv()...))

	// Receipt text & markdown checks.
	textRec := runCLI(t, repo, 0, []string{"receipt"}, withUnset(unsetCIEnv()...))
	for _, want := range []string{"impact (impact:1/4)", "baseline tree:", "source: executed", "impact summary: ran=1 reused=0 total=4"} {
		if !strings.Contains(textRec.Stdout, want) {
			t.Errorf("receipt text missing %q:\n%s", want, textRec.Stdout)
		}
	}
	mdRec := runCLI(t, repo, 0, []string{"receipt", "--format", "markdown"}, withUnset(unsetCIEnv()...))
	for _, want := range []string{"impact (impact:1/4)", "baseline tree", "ran=1 reused=0 total=4", "names omitted"} {
		if !strings.Contains(mdRec.Stdout, want) {
			t.Errorf("receipt markdown missing %q:\n%s", want, mdRec.Stdout)
		}
	}

	// 3. Re-running unchanged tree reuses UnitProof (source=reused).
	reused := runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(reused.Stdout, "reused: impact:1/4 @ tree ") || !strings.Contains(reused.Stdout, "source=reused") {
		t.Fatalf("expected UnitProof reuse:\n%s", reused.Stdout)
	}

	// 4. PYTHONPATH switch causes fingerprint miss -> full fallback (#103).
	envMiss := runCLI(t, repo, 0, []string{"run"},
		withUnset(unsetCIEnv()...),
		withEnv(map[string]string{"PYTHONPATH": "custom_src"}))
	if !strings.Contains(envMiss.Stdout, "verified: all @ tree ") || !strings.Contains(envMiss.Stdout, "fingerprint changed") {
		t.Fatalf("expected PYTHONPATH fingerprint miss:\n%s", envMiss.Stdout)
	}

	// Re-establish baseline on default env before testing #104 impact failures.
	rebaseline := runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(rebaseline.Stdout, "verified: all @ tree ") {
		t.Fatalf("expected rebaseline full run:\n%s", rebaseline.Stdout)
	}

	// 5. #104 missing JUnit XML, exit 5, and skipped-only block on impact runs.
	// Note: #117 requires a fresh full baseline after each failed scoped attempt.
	writeFile(t, filepath.Join(repo, "src/app/math.py"), "def add(a, b):\n    return a + b + 1\n")
	setMode("noxml")
	missXML := runCLI(t, repo, 1, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(missXML.Stderr, "JUnit") {
		t.Fatalf("expected #104 missing JUnit XML block:\n%s", missXML.Stderr)
	}
	setMode("")
	runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
	writeFile(t, filepath.Join(repo, "src/app/math.py"), "def add(a, b):\n    return a + b + 2\n")
	setMode("exit5")
	exit5 := runCLI(t, repo, 1, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(exit5.Stderr, "zero test") {
		t.Fatalf("expected #104 exit 5 block:\n%s", exit5.Stderr)
	}
	setMode("")
	runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
	writeFile(t, filepath.Join(repo, "src/app/math.py"), "def add(a, b):\n    return a + b + 3\n")
	setMode("skipped")
	skipped := runCLI(t, repo, 1, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(skipped.Stderr, "zero test") {
		t.Fatalf("expected #104 skipped-only block:\n%s", skipped.Stderr)
	}

	// 6. --fresh and CI=true bypass cache and impact selection.
	setMode("")
	fresh := runCLI(t, repo, 0, []string{"run", "--fresh"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(fresh.Stdout, "verified: all @ tree ") || !strings.Contains(fresh.Stdout, "fresh run") {
		t.Fatalf("unexpected --fresh output:\n%s", fresh.Stdout)
	}
	ciRun := runCLI(t, repo, 0, []string{"run"},
		withUnset(unsetCIEnv()...),
		withEnv(map[string]string{"CI": "true"}))
	if !strings.Contains(ciRun.Stdout, "verified: all @ tree ") || !strings.Contains(ciRun.Stdout, "CI environment") {
		t.Fatalf("unexpected CI output:\n%s", ciRun.Stdout)
	}

	// 7. Failed rerun on a new tree (or new env) revokes receipt and Stop blocks (#103).
	writeFile(t, filepath.Join(repo, "src/app/math.py"), "def add(a, b):\n    return a + b + 4\n")
	setMode("fail")
	runCLI(t, repo, 1, []string{"run"}, withUnset(unsetCIEnv()...))
	runCLI(t, repo, 1, []string{"check", "--mode", "stop"}, withUnset(unsetCIEnv()...))

	// 8. Corrupt baseline & unit cache fail closed to full all.
	setMode("")
	if err := os.WriteFile(filepath.Join(gitDir, "dfs-impact-baseline.json"), []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "dfs-unit-cache.json"), []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := runCLI(t, repo, 0, []string{"run"}, withUnset(unsetCIEnv()...))
	if !strings.Contains(rec.Stdout, "[NOTE] impact fallback to full suite:") || !strings.Contains(rec.Stdout, "verified: all @ tree ") {
		t.Fatalf("corrupt cache must fail closed:\n%s", rec.Stdout)
	}
}
