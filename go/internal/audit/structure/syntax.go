package structure

import (
	"errors"
	"fmt"
	"strings"

	"github.com/ludo-technologies/grove/python/ast"
	"github.com/ludo-technologies/grove/python/lexer"
	"github.com/ludo-technologies/grove/python/parser"
	"github.com/ludo-technologies/grove/python/token"
)

// SyntaxProblem is a CPython-compatible syntax rejection at a source line.
type SyntaxProblem struct {
	Line    int
	Message string
}

func (p *SyntaxProblem) Error() string {
	return fmt.Sprintf("%d: %s", p.Line, p.Message)
}

// ParseSource parses source with the approved Grove parser and applies the
// CPython 3.13 static limits that Grove intentionally leaves to the runtime:
// 200 nested parentheses, 99 indentation levels, 4300 decimal digits, and the
// EOF empty-suite line location.
func ParseSource(source []byte) (*ast.Module, *SyntaxProblem) {
	tokens, _, err := lexer.Tokenize(source)
	if err != nil {
		return nil, syntaxFromError(err, source)
	}
	depth := 0
	indent := 0
	for _, tok := range tokens {
		switch tok.Kind {
		case token.LParen, token.LBracket, token.LBrace:
			depth++
			if depth > 200 {
				return nil, &SyntaxProblem{
					Line: lineOrOne(tok.Span.Start.Line), Message: "too many nested parentheses",
				}
			}
		case token.RParen, token.RBracket, token.RBrace:
			if depth > 0 {
				depth--
			}
		case token.Indent:
			indent++
			if indent >= 100 {
				return nil, &SyntaxProblem{
					Line: lineOrOne(tok.Span.Start.Line), Message: "too many levels of indentation",
				}
			}
		case token.Dedent:
			if indent > 0 {
				indent--
			}
		case token.Number:
			if digits, over := decimalIntOverLimit(tok.Lit); over {
				return nil, &SyntaxProblem{
					Line: lineOrOne(tok.Span.Start.Line),
					Message: fmt.Sprintf(
						"Exceeds the limit (4300 digits) for integer string conversion: value has %d digits; use sys.set_int_max_str_digits() to increase the limit",
						digits,
					),
				}
			}
		}
	}
	module, err := parser.Parse(source)
	if err != nil {
		return nil, syntaxFromError(err, source)
	}
	return module, nil
}

func syntaxFromError(err error, source []byte) *SyntaxProblem {
	var parseErr *parser.Error
	if errors.As(err, &parseErr) {
		line := lineOrOne(parseErr.Pos.Line)
		message := parseErr.Msg
		if message == "expected an indented block" {
			if total := len(splitLines(string(source))); total > 0 && line > total {
				line = total
			}
		}
		return &SyntaxProblem{Line: line, Message: message}
	}
	var lexErr *lexer.Error
	if errors.As(err, &lexErr) {
		return &SyntaxProblem{Line: lineOrOne(lexErr.Pos.Line), Message: lexErr.Msg}
	}
	return &SyntaxProblem{Line: 1, Message: err.Error()}
}

func lineOrOne(line int) int {
	if line < 1 {
		return 1
	}
	return line
}

// decimalIntOverLimit reports a base-10 integer literal above CPython's default
// 4300-digit integer string conversion limit. Underscores do not count; floats,
// complex literals and power-of-two bases are exempt.
func decimalIntOverLimit(lit string) (int, bool) {
	if lit == "" {
		return 0, false
	}
	lower := strings.ToLower(lit)
	if strings.HasPrefix(lower, "0x") || strings.HasPrefix(lower, "0o") || strings.HasPrefix(lower, "0b") {
		return 0, false
	}
	if strings.ContainsAny(lit, ".eEjJ") {
		return 0, false
	}
	digits := 0
	for i := 0; i < len(lit); i++ {
		c := lit[i]
		if c == '_' {
			continue
		}
		if c < '0' || c > '9' {
			return 0, false
		}
		digits++
	}
	return digits, digits > 4300
}

// splitLines mirrors Python str.splitlines for the line endings relevant to
// Python source files: CRLF, CR and LF, with no trailing empty element.
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	normalized = strings.TrimSuffix(normalized, "\n")
	return strings.Split(normalized, "\n")
}
