package structure

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/ludo-technologies/grove/python/ast"
)

type Finding struct {
	Tag     string
	Subject []string
	Detail  string
}

func (f Finding) String() string {
	return f.Tag + " " + f.Detail
}

func (f Finding) Key() string {
	var builder strings.Builder
	builder.WriteString(f.Tag)
	for _, part := range f.Subject {
		builder.WriteByte(0)
		builder.WriteString(strconv.Itoa(len(part)))
		builder.WriteByte(':')
		builder.WriteString(part)
	}
	return builder.String()
}

func FindStrings(findings []Finding) []string {
	out := make([]string, len(findings))
	for i, finding := range findings {
		out[i] = finding.String()
	}
	return out
}

var (
	stubCommentRE = regexp.MustCompile(`(?i)(?:#|//)\s*(?:\.\.\.|…|(?:the\s+)?rest\s+(?:of\s+(?:the\s+)?(?:code|implementation|body|file|method|function)\s+)?(?:is\s+)?(?:unchanged|omitted|the\s+same)|remaining\s+(?:code|implementation|methods?|functions?)\s+(?:unchanged|omitted)|(?:code|implementation|body)\s+(?:unchanged|omitted|truncated)|same\s+as\s+(?:above|before)|implementation\s+here|unchanged\s+from\s+(?:above|before|original))`)
	todoRE        = regexp.MustCompile(`(?i)(?:#|//)\s*(TODO|FIXME|XXX|HACK)\b`)
)

var abstractBases = map[string]bool{"ABC": true, "ABCMeta": true, "Protocol": true}

var exemptExportNames = map[string]bool{
	"main": true, "setup": true, "teardown_module": true, "teardown_function": true,
	"pytest_sessionstart": true, "pytest_sessionfinish": true, "pytest_collection_modifyitems": true,
	"pytest_configure": true, "pytest_unconfigure": true, "pytest_addoption": true,
}

var exemptExportPrefixes = []string{"pytest_", "test_", "visit_"}

var sourceRoots = map[string]bool{"src": true, "lib": true, "app": true}
var testRoots = map[string]bool{"tests": true, "test": true}

func itoa(value int) string {
	return strconv.Itoa(value)
}

// AnalyzeSources runs the full Python structure audit over already-read sources.
func AnalyzeSources(sources map[string]string, cfg Config, cycleEdges bool) ([]Finding, int, []string) {
	rels := sortedKeys(sources)
	trees := make(map[string]*ast.Module)
	relOf := make(map[string]string)
	moduleOrder := make([]string, 0, len(rels))
	findings := make([]Finding, 0)
	skipped := make([]string, 0)
	for _, rel := range rels {
		tree, problem := ParseSource([]byte(sources[rel]))
		if problem != nil {
			skipped = append(skipped, rel+":"+strconv.Itoa(problem.Line))
			continue
		}
		mod := moduleName(rel)
		if _, exists := trees[mod]; !exists {
			moduleOrder = append(moduleOrder, mod)
		}
		trees[mod] = tree
		relOf[mod] = rel
		findings = append(findings, analyzeModule(rel, tree, cfg)...)
		findings = append(findings, scanTextMarkers(rel, sources[rel])...)
	}
	known := make(map[string]bool, len(trees))
	for mod := range trees {
		known[mod] = true
	}
	graph := make(map[string]map[string]bool, len(trees))
	for _, mod := range moduleOrder {
		graph[mod] = ResolveImports(mod, trees[mod], known)
	}
	findings = append(findings, graphFindings(moduleOrder, graph, relOf, cfg, cycleEdges)...)
	findings = append(findings, checkDeadExports(sources, trees, relOf, cfg)...)
	findings = append(findings, checkTestCoverage(sources, moduleOrder, relOf, cfg)...)
	findings = append(findings, checkDuplicates(trees, moduleOrder, relOf, cfg)...)
	return findings, len(trees), skipped
}

func analyzeModule(rel string, tree *ast.Module, cfg Config) []Finding {
	findings := make([]Finding, 0)
	maxMethods := cfg.Values["max_methods"]
	maxLines := cfg.Values["max_function_lines"]
	maxNesting := cfg.Values["max_nesting"]
	var visit func(ast.Node, []string)
	visit = func(node ast.Node, scope []string) {
		currentScope := scope
		switch typed := node.(type) {
		case *ast.ClassDef:
			currentScope = append(append([]string{}, scope...), typed.Name)
			methods := 0
			for _, stmt := range typed.Body {
				switch stmt.(type) {
				case *ast.FunctionDef, *ast.AsyncFunctionDef:
					methods++
				}
			}
			location := rel + ":" + strconv.Itoa(nodeLine(node)) + ": " + strings.Join(currentScope, ".")
			if methods > maxMethods {
				findings = append(findings, Finding{
					Tag:     "[CLASS]",
					Subject: append([]string{rel}, currentScope...),
					Detail: location + " has " + strconv.Itoa(methods) + " methods (> " +
						strconv.Itoa(maxMethods) + "); split responsibilities",
				})
			}
		case *ast.FunctionDef:
			findings = append(findings, analyzeFunction(rel, node, typed.Name, typed.Body, typed.DecoratorList, scope, cfg, maxLines, maxNesting)...)
			currentScope = append(append([]string{}, scope...), typed.Name)
		case *ast.AsyncFunctionDef:
			findings = append(findings, analyzeFunction(rel, node, typed.Name, typed.Body, typed.DecoratorList, scope, cfg, maxLines, maxNesting)...)
			currentScope = append(append([]string{}, scope...), typed.Name)
		}
		for _, child := range children(node) {
			visit(child, currentScope)
		}
	}
	visit(tree, nil)
	return findings
}

func analyzeFunction(rel string, node ast.Node, name string, body []ast.Stmt, decorators []ast.Expr, scope []string, cfg Config, maxLines, maxNesting int) []Finding {
	currentScope := append(append([]string{}, scope...), name)
	subject := append([]string{rel}, currentScope...)
	location := rel + ":" + strconv.Itoa(nodeLine(node)) + ": " + strings.Join(currentScope, ".")
	findings := make([]Finding, 0)
	length := spanLines(node)
	if length > maxLines {
		findings = append(findings, Finding{
			Tag: "[FUNC_LEN]", Subject: subject,
			Detail: location + "() is " + strconv.Itoa(length) + " lines (> " +
				strconv.Itoa(maxLines) + "); extract helpers",
		})
	}
	depth := nestingDepth(node, 0)
	if depth > maxNesting {
		findings = append(findings, Finding{
			Tag: "[NEST]", Subject: subject,
			Detail: location + "() nests " + strconv.Itoa(depth) + " levels (> " +
				strconv.Itoa(maxNesting) + "); use guard clauses",
		})
	}
	if reason := bodyStub(body, decorators); reason != "" {
		tag := "[STUB]"
		if strings.HasPrefix(name, "test_") {
			tag = "[VACUOUS_TEST]"
		}
		findings = append(findings, Finding{
			Tag: tag, Subject: subject, Detail: location + "(): " + reason,
		})
	}
	return findings
}

func nestingDepth(node ast.Node, depth int) int {
	worst := depth
	for _, child := range children(node) {
		switch child.(type) {
		case *ast.FunctionDef, *ast.AsyncFunctionDef, *ast.Lambda:
			continue
		}
		inner := depth
		switch child.(type) {
		case *ast.If, *ast.For, *ast.AsyncFor, *ast.While, *ast.With, *ast.AsyncWith,
			*ast.Try, *ast.IfExp, *ast.Match:
			inner++
		}
		if childDepth := nestingDepth(child, inner); childDepth > worst {
			worst = childDepth
		}
	}
	return worst
}

func isStringExpr(stmt ast.Stmt) bool {
	expr, ok := stmt.(*ast.ExprStmt)
	if !ok {
		return false
	}
	value, ok := expr.Value.(*ast.Constant)
	if !ok {
		return false
	}
	_, isString := value.Value.(string)
	return isString
}

func isAbstractMethod(decorators []ast.Expr) bool {
	for _, decorator := range decorators {
		name := exprName(decorator)
		if name == "abstractmethod" || name == "abstractproperty" {
			return true
		}
	}
	return false
}

func bodyStub(original []ast.Stmt, decorators []ast.Expr) string {
	if isAbstractMethod(decorators) {
		return ""
	}
	body := make([]ast.Stmt, 0, len(original))
	for _, stmt := range original {
		if !isStringExpr(stmt) {
			body = append(body, stmt)
		}
	}
	if len(original) > 0 && isStringExpr(original[0]) {
		body = original[1:]
	}
	if len(body) == 0 {
		return "empty body (docstring only)"
	}
	if len(body) == 1 {
		only := body[0]
		switch typed := only.(type) {
		case *ast.Pass:
			return "body is only `pass`"
		case *ast.ExprStmt:
			if constant, ok := typed.Value.(*ast.Constant); ok {
				if _, isEllipsis := constant.Value.(ast.EllipsisValue); isEllipsis {
					return "body is only `...`"
				}
			}
		case *ast.Raise:
			name := ""
			switch exc := typed.Exc.(type) {
			case *ast.Call:
				name = exprName(exc.Func)
			case *ast.Name:
				name = exc.Id
			}
			if name == "NotImplementedError" {
				return "raises NotImplementedError outside an abstract method"
			}
		}
	}
	return ""
}

func scanTextMarkers(rel, text string) []Finding {
	findings := make([]Finding, 0)
	for index, line := range splitLines(text) {
		label := ""
		if stubCommentRE.MatchString(line) {
			label = "elision marker (context-truncated generation)"
		} else if todoRE.MatchString(line) {
			label = "placeholder marker"
		} else {
			continue
		}
		marker := strings.TrimSpace(line)
		findings = append(findings, Finding{
			Tag:     "[STUB]",
			Subject: []string{rel, "", marker},
			Detail: rel + ":" + strconv.Itoa(index+1) + ": " + label + ": " + firstRunes(marker, 70),
		})
	}
	return findings
}

func firstRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

type publicSymbol struct {
	name string
	line int
}

func publicSymbols(tree *ast.Module) []publicSymbol {
	out := make([]publicSymbol, 0)
	for _, node := range tree.Body {
		switch typed := node.(type) {
		case *ast.FunctionDef:
			if exportedName(typed.Name) {
				out = append(out, publicSymbol{typed.Name, nodeLine(typed)})
			}
		case *ast.AsyncFunctionDef:
			if exportedName(typed.Name) {
				out = append(out, publicSymbol{typed.Name, nodeLine(typed)})
			}
		case *ast.ClassDef:
			if exportedName(typed.Name) {
				out = append(out, publicSymbol{typed.Name, nodeLine(typed)})
			}
		case *ast.Assign:
			if len(typed.Targets) == 1 {
				if target, ok := typed.Targets[0].(*ast.Name); ok && isUpperName(target.Id) && !strings.HasPrefix(target.Id, "_") {
					out = append(out, publicSymbol{target.Id, nodeLine(typed)})
				}
			}
		}
	}
	return out
}

func exportedName(name string) bool {
	if strings.HasPrefix(name, "_") || exemptExportNames[name] {
		return false
	}
	for _, prefix := range exemptExportPrefixes {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}
	return true
}

func isUpperName(name string) bool {
	if name == "" {
		return false
	}
	return strings.ToUpper(name) == name && strings.ToLower(name) != name
}

func checkDeadExports(sources map[string]string, trees map[string]*ast.Module, relOf map[string]string, cfg Config) []Finding {
	limit := cfg.Values["max_dead_exports"]
	if limit < 0 {
		return nil
	}
	relList := sortedKeys(sources)
	parts := make([]string, 0, len(relList))
	for _, rel := range relList {
		if !testRoots[firstPart(rel)] {
			parts = append(parts, sources[rel])
		}
	}
	corpus := strings.Join(parts, "\n")
	failures := make([]Finding, 0)
	for _, mod := range sortedKeys(trees) {
		rel := relOf[mod]
		if testRoots[firstPart(rel)] {
			continue
		}
		for _, symbol := range publicSymbols(trees[mod]) {
			if strings.Count(corpus, symbol.name) > 1 {
				continue
			}
			failures = append(failures, Finding{
				Tag: "[DEAD]", Subject: []string{rel, symbol.name},
				Detail: rel + ":" + strconv.Itoa(symbol.line) + ": '" + symbol.name + "' is never referenced",
			})
		}
	}
	if len(failures) <= limit {
		return nil
	}
	return failures
}

func checkTestCoverage(sources map[string]string, moduleOrder []string, relOf map[string]string, cfg Config) []Finding {
	if cfg.Values["require_test_for_src"] <= 0 {
		return nil
	}
	testStems := make(map[string]bool)
	for _, rel := range sortedKeys(sources) {
		if !testRoots[firstPart(rel)] {
			continue
		}
		stem := pathStem(rel)
		testStems[stem] = true
		if strings.HasPrefix(stem, "test_") {
			testStems[strings.TrimPrefix(stem, "test_")] = true
		} else if strings.HasSuffix(stem, "_test") {
			testStems[strings.TrimSuffix(stem, "_test")] = true
		}
	}
	failures := make([]Finding, 0)
	for _, mod := range moduleOrder {
		rel := relOf[mod]
		if !sourceRoots[firstPart(rel)] {
			continue
		}
		stem := pathStem(rel)
		if stem == "__init__" || testStems[stem] {
			continue
		}
		failures = append(failures, Finding{
			Tag: "[TEST_GAP]", Subject: []string{rel},
			Detail: rel + ": no test file (expected tests/test_" + stem + ".py or tests/" + stem + "_test.py)",
		})
	}
	return failures
}

func checkDuplicates(trees map[string]*ast.Module, moduleOrder []string, relOf map[string]string, cfg Config) []Finding {
	minLines := cfg.Values["max_dup_lines"]
	if minLines <= 0 {
		return nil
	}
	type firstSeen struct {
		rel  string
		line int
	}
	seen := make(map[string]firstSeen)
	failures := make([]Finding, 0)
	for _, mod := range moduleOrder {
		rel := relOf[mod]
		shapes, order := functionShapes(trees[mod], minLines)
		for _, shape := range order {
			line := shapes[shape]
			first, exists := seen[shape]
			if !exists {
				seen[shape] = firstSeen{rel, line}
				continue
			}
			if isMirroredCopy(rel, first.rel) {
				continue
			}
			failures = append(failures, Finding{
				Tag: "[DUP]", Subject: []string{rel, shape},
				Detail: rel + ":" + strconv.Itoa(line) + ": function body duplicates " +
					first.rel + ":" + strconv.Itoa(first.line),
			})
		}
	}
	return failures
}

func isMirroredCopy(rel, other string) bool {
	a := strings.Split(rel, "/")
	b := strings.Split(other, "/")
	length := len(a)
	if len(b) < length {
		length = len(b)
	}
	if len(a) == len(b) {
		return false
	}
	for i := 1; i <= length; i++ {
		if a[len(a)-i] != b[len(b)-i] {
			return false
		}
	}
	return true
}

func firstPart(rel string) string {
	if index := strings.IndexByte(rel, '/'); index >= 0 {
		return rel[:index]
	}
	return rel
}

func pathStem(rel string) string {
	base := rel
	if index := strings.LastIndexByte(base, '/'); index >= 0 {
		base = base[index+1:]
	}
	if index := strings.LastIndexByte(base, '.'); index > 0 {
		return base[:index]
	}
	return base
}

func sortedKeys[V any](items map[string]V) []string {
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// ApplyTolerance absorbs up to allowed_* findings per class and reports counts.
func ApplyTolerance(failures []string, cfg Config) ([]string, map[string][2]int) {
	seen := make(map[string]int)
	absorbed := make(map[string]int)
	kept := make([]string, 0)
	for _, message := range failures {
		tag := message
		if index := strings.IndexByte(message, ' '); index >= 0 {
			tag = message[:index]
		}
		limit := 0
		if key, known := TagKeys[tag]; known {
			limit = cfg.Values[key]
		}
		seen[tag]++
		if limit != 0 && seen[tag] <= limit {
			absorbed[tag]++
			continue
		}
		kept = append(kept, message)
	}
	report := make(map[string][2]int, len(absorbed))
	tags := make([]string, 0, len(absorbed))
	for tag := range absorbed {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	for _, tag := range tags {
		report[tag] = [2]int{absorbed[tag], seen[tag]}
	}
	return kept, report
}

func CountBaselineClasses(findings []Finding) map[string]int {
	counts := make(map[string]int, len(RatchetKeys))
	for _, key := range RatchetKeys {
		counts[key] = 0
	}
	for _, finding := range findings {
		if key, ok := TagKeys[finding.Tag]; ok {
			counts[key]++
		}
	}
	return counts
}

func FormatSkipped(skipped []string) string {
	limit := len(skipped)
	if limit > 5 {
		limit = 5
	}
	parts := make([]string, 0, limit)
	for _, item := range skipped[:limit] {
		parts = append(parts, quotePython(item))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func quotePython(value string) string {
	var builder strings.Builder
	builder.WriteByte('\'')
	for _, r := range value {
		switch r {
		case '\\':
			builder.WriteString(`\\`)
		case '\'':
			builder.WriteString(`\'`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			builder.WriteRune(r)
		}
	}
	builder.WriteByte('\'')
	return builder.String()
}

func ToleranceTail(report map[string][2]int) string {
	if len(report) == 0 {
		return ""
	}
	tags := make([]string, 0, len(report))
	for tag := range report {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	parts := make([]string, 0, len(tags))
	for _, tag := range tags {
		counts := report[tag]
		parts = append(parts, fmt.Sprintf("%s %d/%d", tag, counts[0], counts[1]))
	}
	return " (baseline tolerated: " + strings.Join(parts, ", ") + ")"
}
