package structure

import (
	"reflect"

	"github.com/ludo-technologies/grove/python/ast"
)

var astBaseType = reflect.TypeOf(ast.Base{})

// children returns the direct AST child nodes in CPython field order. Grove
// keeps emitted node metadata in Base, which is ignored here.
func children(node ast.Node) []ast.Node {
	if node == nil {
		return nil
	}
	value := reflect.ValueOf(node)
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return nil
		}
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return nil
	}
	out := make([]ast.Node, 0, 4)
	typ := value.Type()
	for i := 0; i < value.NumField(); i++ {
		field := typ.Field(i)
		if field.Name == "Base" && field.Type == astBaseType {
			continue
		}
		appendChildNodes(&out, value.Field(i))
	}
	return out
}

func appendChildNodes(out *[]ast.Node, value reflect.Value) {
	switch value.Kind() {
	case reflect.Interface, reflect.Pointer:
		if value.IsNil() {
			return
		}
		if node, ok := value.Interface().(ast.Node); ok {
			*out = append(*out, node)
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < value.Len(); i++ {
			appendChildNodes(out, value.Index(i))
		}
	case reflect.Struct:
		if value.CanAddr() {
			if node, ok := value.Addr().Interface().(ast.Node); ok {
				*out = append(*out, node)
			}
		}
	}
}

func walkPreOrder(node ast.Node, visit func(ast.Node)) {
	if node == nil {
		return
	}
	visit(node)
	for _, child := range children(node) {
		walkPreOrder(child, visit)
	}
}

func walkBFS(node ast.Node, visit func(ast.Node)) {
	if node == nil {
		return
	}
	queue := []ast.Node{node}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		visit(current)
		queue = append(queue, children(current)...)
	}
}

func exprName(node ast.Node) string {
	switch typed := node.(type) {
	case *ast.Attribute:
		return typed.Attr
	case *ast.Name:
		return typed.Id
	default:
		return ""
	}
}

func spanLines(node ast.Node) int {
	start := node.Pos().Line
	end := node.End().Line
	if start < 1 {
		start = 1
	}
	if end < start {
		end = start
	}
	return end - start + 1
}

func nodeLine(node ast.Node) int {
	line := node.Pos().Line
	if line < 1 {
		return 1
	}
	return line
}
