package architecture

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const (
	layerInteraction    = "interaction"
	layerApplication    = "application"
	layerCapability     = "capability"
	layerInfrastructure = "infrastructure"
	layerTests          = "tests"
)

type classRule struct {
	dir   string
	layer string
}

type violation struct {
	source string
	target string
	path   []string
	rule   string
}

func (v violation) String() string {
	return fmt.Sprintf("%s: %s -> %s [%s]", v.rule, v.source, v.target, strings.Join(v.path, " -> "))
}

type report struct {
	production int
	violations []violation
}

func defaultRules() []classRule {
	return []classRule{
		{"cmd/dfs-cli", layerInteraction},
		{"internal/cli", layerInteraction},
		{"internal/output", layerInteraction},
		{"internal/run", layerApplication},
		{"internal/check", layerApplication},
		{"internal/install", layerApplication},
		{"internal/handoff", layerApplication},
		{"internal/receiptview", layerApplication},
		{"internal/testplan", layerCapability},
		{"internal/engine", layerCapability},
		{"internal/gate", layerCapability},
		{"internal/receipt", layerCapability},
		{"internal/reuse", layerCapability},
		{"internal/audit/hygiene", layerCapability},
		{"internal/audit/leak", layerCapability},
		{"internal/audit/repomap", layerCapability},
		{"internal/audit/structure", layerCapability},
		{"internal/config", layerInfrastructure},
		{"internal/fsio", layerInfrastructure},
		{"internal/git", layerInfrastructure},
		{"internal/process", layerInfrastructure},
		{"internal/storage", layerInfrastructure},
	}
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	workingDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Clean(filepath.Join(workingDir, "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("cannot locate go module root from %s: %v", workingDir, err)
	}
	return root
}

func readModule(root string) (string, error) {
	body, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module ")), nil
		}
	}
	return "", fmt.Errorf("go.mod has no module directive")
}

func setGoEnv(env []string, overrides map[string]string) []string {
	keys := map[string]bool{}
	for key := range overrides {
		keys[key] = true
	}
	result := make([]string, 0, len(env)+len(overrides))
	for _, item := range env {
		key := item
		if index := strings.IndexByte(item, '='); index >= 0 {
			key = item[:index]
		}
		if !keys[key] {
			result = append(result, item)
		}
	}
	for key, value := range overrides {
		result = append(result, key+"="+value)
	}
	return result
}

func runGoList(root, goos string) (map[string][]string, error) {
	cmd := exec.Command("go", "list", "-f", `{{.ImportPath}}|{{join .Imports ","}}`, "./...")
	cmd.Dir = root
	cmd.Env = setGoEnv(os.Environ(), map[string]string{
		"GOOS": goos, "GOARCH": "amd64", "CGO_ENABLED": "0",
	})
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go list failed (GOOS=%s): %v: %s", goos, err, strings.TrimSpace(stderr.String()))
	}
	graph, err := parseGoList(stdout.String())
	if err != nil {
		return nil, fmt.Errorf("go list parse failed (GOOS=%s): %w", goos, err)
	}
	return graph, nil
}

func parseGoList(output string) (map[string][]string, error) {
	if strings.TrimSpace(output) == "" {
		return nil, errors.New("go list returned no packages")
	}
	graph := map[string][]string{}
	for _, line := range strings.Split(strings.TrimRight(output, "\r\n"), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		pkg, importsText, ok := strings.Cut(line, "|")
		if !ok || strings.TrimSpace(pkg) == "" {
			return nil, fmt.Errorf("malformed go list line %q", line)
		}
		pkg = strings.TrimSpace(pkg)
		if _, duplicate := graph[pkg]; duplicate {
			return nil, fmt.Errorf("duplicate package entry %s", pkg)
		}
		imports := []string{}
		if strings.TrimSpace(importsText) != "" {
			for _, item := range strings.Split(importsText, ",") {
				item = strings.TrimSpace(item)
				if item != "" {
					imports = append(imports, item)
				}
			}
		}
		graph[pkg] = imports
	}
	if len(graph) == 0 {
		return nil, errors.New("go list returned no packages")
	}
	return graph, nil
}

func validLayer(value string) bool {
	switch value {
	case layerInteraction, layerApplication, layerCapability, layerInfrastructure, layerTests:
		return true
	}
	return false
}

func classify(module, pkg string, rules []classRule) (string, error) {
	if pkg == module {
		return "", fmt.Errorf("root package %s is unclassified", pkg)
	}
	if !strings.HasPrefix(pkg, module+"/") {
		return "", fmt.Errorf("package %s is outside module %s", pkg, module)
	}
	rel := strings.TrimPrefix(pkg, module+"/")
	if rel == "tests" || strings.HasPrefix(rel, "tests/") || rel == "testdata" ||
		strings.HasPrefix(rel, "testdata/") || strings.Contains(rel, "/testdata/") {
		return layerTests, nil
	}
	matched := ""
	for _, rule := range rules {
		if !validLayer(rule.layer) {
			return "", fmt.Errorf("unknown layer %q for %s", rule.layer, rule.dir)
		}
		if rule.dir != rel {
			continue
		}
		if matched != "" && matched != rule.layer {
			return "", fmt.Errorf("classification conflict for %s: %s vs %s", rel, matched, rule.layer)
		}
		matched = rule.layer
	}
	if matched == "" {
		return "", fmt.Errorf("unclassified production package %s", pkg)
	}
	return matched, nil
}

func directAllowed(from, to string) bool {
	if from == layerTests {
		return true
	}
	switch from {
	case layerInteraction:
		return to == layerInteraction || to == layerApplication || to == layerInfrastructure
	case layerApplication:
		return to == layerCapability || to == layerInfrastructure
	case layerCapability:
		return to == layerCapability
	case layerInfrastructure:
		return to == layerInfrastructure
	}
	return false
}

func transitiveAllowed(from, to string) bool {
	if from == layerTests || from == layerInteraction {
		return true
	}
	switch from {
	case layerApplication:
		return to == layerCapability || to == layerInfrastructure
	case layerCapability:
		return to == layerCapability
	case layerInfrastructure:
		return to == layerInfrastructure
	}
	return false
}

func directRule(from, to string) string {
	switch {
	case from == layerApplication && to == layerApplication:
		return "application isolation: run and check must not import each other"
	case from == layerCapability && to == layerInfrastructure:
		return "capability layer must not depend on infrastructure"
	case from == layerCapability && to == layerApplication:
		return "capability layer must not depend on application"
	case from == layerCapability && to == layerInteraction:
		return "capability layer must not depend on interaction"
	case from == layerInfrastructure && to != layerInfrastructure:
		return "infrastructure layer must not depend on upper layers"
	case from == layerInteraction && to == layerCapability:
		return "interaction layer may not import capability packages directly"
	case from == layerApplication && to != layerCapability && to != layerInfrastructure:
		return "application layer may only depend on capability and infrastructure"
	case from == layerInteraction && to == layerTests:
		return "interaction layer must not import test packages"
	case from == layerApplication && to == layerTests:
		return "application layer must not import test packages"
	case from == layerCapability && to == layerTests:
		return "capability layer must not import test packages"
	case from == layerInfrastructure && to == layerTests:
		return "infrastructure layer must not import test packages"
	}
	return fmt.Sprintf("layer dependency direction: %s may not import %s", from, to)
}

func analyze(module string, graph map[string][]string, rules []classRule) (report, error) {
	classes := map[string]string{}
	for pkg := range graph {
		layer, err := classify(module, pkg, rules)
		if err != nil {
			return report{}, err
		}
		classes[pkg] = layer
	}
	result := report{}
	for _, layer := range classes {
		if layer != layerTests {
			result.production++
		}
	}
	if result.production == 0 {
		return report{}, errors.New("no production packages found")
	}
	internal := func(imp string) bool {
		return imp == module || strings.HasPrefix(imp, module+"/")
	}
	for pkg, imports := range graph {
		for _, imp := range imports {
			if internal(imp) {
				if _, ok := graph[imp]; !ok {
					return report{}, fmt.Errorf("unknown internal import %s from %s", imp, pkg)
				}
			}
		}
	}
	seen := map[string]bool{}
	add := func(v violation) {
		key := v.source + "|" + v.target + "|" + v.rule + "|" + strings.Join(v.path, ">")
		if !seen[key] {
			seen[key] = true
			result.violations = append(result.violations, v)
		}
	}
	for source, imports := range graph {
		fromLayer := classes[source]
		if fromLayer == layerTests {
			continue
		}
		for _, target := range imports {
			if !internal(target) {
				continue
			}
			toLayer := classes[target]
			if directAllowed(fromLayer, toLayer) {
				continue
			}
			add(violation{
				source: source, target: target, path: []string{source, target}, rule: directRule(fromLayer, toLayer),
			})
		}
	}
	for source := range graph {
		fromLayer := classes[source]
		if fromLayer == layerTests {
			continue
		}
		parent := map[string]string{}
		visited := map[string]bool{source: true}
		queue := []string{source}
		for len(queue) > 0 {
			current := queue[0]
			queue = queue[1:]
			for _, next := range graph[current] {
				if !internal(next) {
					continue
				}
				if _, ok := graph[next]; !ok {
					continue
				}
				if visited[next] {
					continue
				}
				visited[next] = true
				parent[next] = current
				queue = append(queue, next)
				if transitiveAllowed(fromLayer, classes[next]) {
					continue
				}
				path := []string{next}
				for cursor := current; cursor != ""; cursor = parent[cursor] {
					path = append(path, cursor)
					if cursor == source {
						break
					}
				}
				for left, right := 0, len(path)-1; left < right; left, right = left+1, right-1 {
					path[left], path[right] = path[right], path[left]
				}
				if len(path) <= 2 {
					continue // direct edge already carries the exact rule
				}
				add(violation{
					source: source, target: next, path: path,
					rule: "shared-package bypass: " + directRule(fromLayer, classes[next]),
				})
			}
		}
	}
	sort.Slice(result.violations, func(left, right int) bool {
		return result.violations[left].String() < result.violations[right].String()
	})
	return result, nil
}

func formatViolations(items []violation) string {
	lines := make([]string, 0, len(items))
	for _, item := range items {
		lines = append(lines, item.String())
	}
	return strings.Join(lines, "\n")
}

func TestProductionArchitectureWindowsAndLinux(t *testing.T) {
	root := moduleRoot(t)
	module, err := readModule(root)
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	rules := defaultRules()
	for _, goos := range []string{"windows", "linux"} {
		graph, scanErr := runGoList(root, goos)
		if scanErr != nil {
			t.Fatalf("architecture scan failed: %v", scanErr)
		}
		result, analyzeErr := analyze(module, graph, rules)
		if analyzeErr != nil {
			t.Fatalf("architecture analysis failed (GOOS=%s): %v", goos, analyzeErr)
		}
		if len(result.violations) > 0 {
			t.Fatalf(
				"architecture violations (GOOS=%s, %d production packages):\n%s",
				goos, result.production, formatViolations(result.violations),
			)
		}
	}
}

func fixtureModule() string {
	return "example.com/dfs-go"
}

func TestArchitectureAllowsSharedReceiptRules(t *testing.T) {
	module := fixtureModule()
	graph := map[string][]string{
		module + "/internal/run":     {module + "/internal/receipt"},
		module + "/internal/check":   {module + "/internal/receipt"},
		module + "/internal/receipt": nil,
	}
	rules := []classRule{
		{"internal/run", layerApplication},
		{"internal/check", layerApplication},
		{"internal/receipt", layerCapability},
	}
	result, err := analyze(module, graph, rules)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.violations) != 0 {
		t.Fatalf("expected no violations, got: %s", formatViolations(result.violations))
	}
}

func TestArchitectureRejectsCheckImportingRun(t *testing.T) {
	module := fixtureModule()
	graph := map[string][]string{
		module + "/internal/check":   {module + "/internal/run"},
		module + "/internal/run":     nil,
		module + "/internal/receipt": nil,
	}
	rules := []classRule{
		{"internal/check", layerApplication},
		{"internal/run", layerApplication},
		{"internal/receipt", layerCapability},
	}
	result, err := analyze(module, graph, rules)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	found := false
	for _, item := range result.violations {
		if item.source == module+"/internal/check" && item.target == module+"/internal/run" &&
			strings.Contains(item.rule, "application isolation") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected check -> run violation, got: %s", formatViolations(result.violations))
	}
}

func TestArchitectureRejectsCapabilityImportingGit(t *testing.T) {
	module := fixtureModule()
	graph := map[string][]string{
		module + "/internal/gate":    {module + "/internal/git"},
		module + "/internal/git":     nil,
		module + "/internal/receipt": nil,
	}
	rules := []classRule{
		{"internal/gate", layerCapability},
		{"internal/git", layerInfrastructure},
		{"internal/receipt", layerCapability},
	}
	result, err := analyze(module, graph, rules)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	found := false
	for _, item := range result.violations {
		if item.source == module+"/internal/gate" && item.target == module+"/internal/git" &&
			strings.Contains(item.rule, "capability layer must not depend on infrastructure") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected capability -> git violation, got: %s", formatViolations(result.violations))
	}
}

func TestArchitectureRejectsInfrastructureImportingApplication(t *testing.T) {
	module := fixtureModule()
	graph := map[string][]string{
		module + "/internal/storage": {module + "/internal/run"},
		module + "/internal/run":     nil,
		module + "/internal/receipt": nil,
	}
	rules := []classRule{
		{"internal/storage", layerInfrastructure},
		{"internal/run", layerApplication},
		{"internal/receipt", layerCapability},
	}
	result, err := analyze(module, graph, rules)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	found := false
	for _, item := range result.violations {
		if item.source == module+"/internal/storage" && item.target == module+"/internal/run" &&
			strings.Contains(item.rule, "infrastructure layer must not depend on upper layers") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected infrastructure -> application violation, got: %s", formatViolations(result.violations))
	}
}

func TestArchitectureRejectsSharedPackageBypass(t *testing.T) {
	module := fixtureModule()
	graph := map[string][]string{
		module + "/internal/check":   {module + "/internal/shared"},
		module + "/internal/shared":  {module + "/internal/run"},
		module + "/internal/run":     nil,
		module + "/internal/shared2": nil,
	}
	rules := []classRule{
		{"internal/check", layerApplication},
		{"internal/shared", layerInfrastructure},
		{"internal/shared2", layerInfrastructure},
		{"internal/run", layerApplication},
	}
	result, err := analyze(module, graph, rules)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	found := false
	for _, item := range result.violations {
		if item.source == module+"/internal/check" && item.target == module+"/internal/run" &&
			strings.Contains(item.rule, "shared-package bypass") &&
			strings.Contains(strings.Join(item.path, " -> "), "/internal/shared") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected check -> shared -> run bypass violation, got: %s", formatViolations(result.violations))
	}
}

func TestArchitectureRejectsUnclassifiedAndConflictingPackages(t *testing.T) {
	module := fixtureModule()
	rules := defaultRules()
	graph := map[string][]string{
		module + "/internal/run":   nil,
		module + "/internal/utils": nil,
	}
	if _, err := analyze(module, graph, rules); err == nil || !strings.Contains(err.Error(), "unclassified") {
		t.Fatalf("expected unclassified package error, got %v", err)
	}
	conflictRules := []classRule{
		{"internal/shared", layerInfrastructure},
		{"internal/shared", layerCapability},
	}
	conflictGraph := map[string][]string{module + "/internal/shared": nil}
	if _, err := analyze(module, conflictGraph, conflictRules); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("expected classification conflict error, got %v", err)
	}
}

func TestArchitectureRejectsMissingProductionAndScanFailure(t *testing.T) {
	module := fixtureModule()
	onlyTests := map[string][]string{module + "/tests/architecture": nil}
	if _, err := analyze(module, onlyTests, defaultRules()); err == nil || !strings.Contains(err.Error(), "no production") {
		t.Fatalf("expected no-production error, got %v", err)
	}
	if _, err := parseGoList(""); err == nil {
		t.Fatal("expected empty go list output to fail")
	}
	if _, err := parseGoList("malformed line without separator"); err == nil {
		t.Fatal("expected malformed go list line to fail")
	}
	missing := t.TempDir()
	if _, err := runGoList(missing, "windows"); err == nil {
		t.Fatal("expected go list scan failure outside a Go module")
	}
}
