package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestGateHygieneContract(t *testing.T) {
	e2eParallel(t)
	repo := initRepo(t, filepath.Join(t.TempDir(), "gate-hygiene"))
	writeFile(t, filepath.Join(repo, "go.mod"), "module example.com/gatehygiene\n\ngo 1.26\n")
	writeFile(t, filepath.Join(repo, ".dfs.toml"), `
[gate.hygiene]
forbid_filenames = ["*_wave_*", "re:^tmp_"]

[gate.hygiene.max_lines_by_glob]
"ui/**/*.go" = 10
`)

	schema := runCLI(t, repo, 0, []string{"inspect", "--schema"})
	requireContains(t, schema.Stdout, "[gate.hygiene]", "schema includes [gate.hygiene]")
	requireContains(t, schema.Stdout, "forbid_filenames", "schema includes forbid_filenames")
	requireContains(t, schema.Stdout, "max_lines_by_glob", "schema includes max_lines_by_glob")

	badWave := filepath.Join(repo, "pkg", "view_wave_2.go")
	badTmp := filepath.Join(repo, "pkg", "tmp_note.txt")
	bigUI := filepath.Join(repo, "ui", "nested", "panel.go")
	writeFile(t, badWave, "package pkg\n")
	writeFile(t, badTmp, "temp\n")
	writeFile(t, bigUI, strings.Repeat("// line\n", 11))
	runGit(t, repo, "add", ".")

	preFail := runCLI(t, repo, 1, []string{"check", "--mode", "pre-commit", "--only", "hygiene"})
	requireContains(t, preFail.Stderr, "[FORBID_NAME] pkg/view_wave_2.go", "pre-commit forbids glob filename")
	requireContains(t, preFail.Stderr, "[FORBID_NAME] pkg/tmp_note.txt", "pre-commit forbids regex filename")
	requireContains(t, preFail.Stderr, "[BLOAT] ui/nested/panel.go", "pre-commit enforces max_lines_by_glob")

	ciFail := runCLI(t, repo, 1, []string{"check", "--mode", "ci", "--only", "hygiene"})
	requireContains(t, ciFail.Stderr, "[FORBID_NAME] pkg/view_wave_2.go", "ci forbids glob filename")
	requireContains(t, ciFail.Stderr, "[FORBID_NAME] pkg/tmp_note.txt", "ci forbids regex filename")
	requireContains(t, ciFail.Stderr, "[BLOAT] ui/nested/panel.go", "ci enforces max_lines_by_glob")

	// Rename forbidden files and shrink UI file; both pre-commit and ci pass.
	runGit(t, repo, "rm", "-f", "pkg/view_wave_2.go", "pkg/tmp_note.txt")
	writeFile(t, filepath.Join(repo, "pkg", "view.go"), "package pkg\n")
	writeFile(t, bigUI, strings.Repeat("// line\n", 10))
	runGit(t, repo, "add", ".")

	runCLI(t, repo, 0, []string{"check", "--mode", "pre-commit", "--only", "hygiene"})
	runCLI(t, repo, 0, []string{"check", "--mode", "ci", "--only", "hygiene"})

	// Invalid [gate.hygiene] fails closed with 2-line [BLOCK]/[NEXT].
	writeFile(t, filepath.Join(repo, ".dfs.toml"), `
[gate.hygiene]
unknown_key = true
`)
	badCfg := runCLI(t, repo, 1, []string{"check", "--mode", "ci", "--only", "hygiene"})
	requireTwoLineBlock(t, badCfg.Stderr)
}
