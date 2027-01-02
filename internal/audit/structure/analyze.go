package structure

import (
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

func sortedKeys[V any](items map[string]V) []string {
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
