package structure

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/ludo-technologies/grove/python/ast"
)

// functionShapes maps each qualifying function's normalized shape to the last
// line of that shape in BFS order, matching the Python ast.walk implementation.
func functionShapes(tree *ast.Module, minLines int) (map[string]int, []string) {
	shapes := make(map[string]int)
	order := make([]string, 0)
	walkBFS(tree, func(node ast.Node) {
		switch typed := node.(type) {
		case *ast.FunctionDef:
			if spanLines(typed) < minLines {
				return
			}
			shape := normalizedShape(typed)
			if _, exists := shapes[shape]; !exists {
				order = append(order, shape)
			}
			shapes[shape] = nodeLine(typed)
		case *ast.AsyncFunctionDef:
			if spanLines(typed) < minLines {
				return
			}
			shape := normalizedShape(typed)
			if _, exists := shapes[shape]; !exists {
				order = append(order, shape)
			}
			shapes[shape] = nodeLine(typed)
		}
	})
	return shapes, order
}

func normalizedShape(node ast.Node) string {
	args, body, _ := functionParts(node)
	var builder strings.Builder
	builder.WriteString("FunctionDef(")
	builder.WriteString(shapeArgs(args, true))
	builder.WriteString(",")
	builder.WriteString(shapeSlice(body))
	builder.WriteString(",None)")
	return builder.String()
}

func functionParts(node ast.Node) (*ast.Arguments, []ast.Stmt, ast.Expr) {
	switch typed := node.(type) {
	case *ast.FunctionDef:
		return typed.Args, typed.Body, typed.Returns
	case *ast.AsyncFunctionDef:
		return typed.Args, typed.Body, typed.Returns
	default:
		return nil, nil, nil
	}
}

func shapeArgs(args *ast.Arguments, outer bool) string {
	if args == nil {
		return "Arguments(None)"
	}
	posonly := "[]"
	defaults := "[]"
	kwDefaults := "[]"
	if !outer {
		posonly = shapeValue(reflect.ValueOf(args.PosOnlyArgs))
		defaults = shapeValue(reflect.ValueOf(args.Defaults))
		kwDefaults = shapeValue(reflect.ValueOf(args.KwDefaults))
	}
	return "Arguments(" + posonly + "," +
		shapeValue(reflect.ValueOf(args.Args)) + "," +
		shapeValue(reflect.ValueOf(args.VarArg)) + "," +
		shapeValue(reflect.ValueOf(args.KwOnlyArgs)) + "," +
		kwDefaults + "," +
		shapeValue(reflect.ValueOf(args.KwArg)) + "," +
		defaults + ")"
}

func shapeSlice[T any](items []T) string {
	return shapeValue(reflect.ValueOf(items))
}

func shapeValue(value reflect.Value) string {
	if !value.IsValid() {
		return "None"
	}
	switch value.Kind() {
	case reflect.Interface, reflect.Pointer:
		if value.IsNil() {
			return "None"
		}
		if value.Kind() == reflect.Interface {
			return shapeValue(value.Elem())
		}
		if node, ok := value.Interface().(ast.Node); ok {
			return shapeNode(node)
		}
		return shapeValue(value.Elem())
	case reflect.Slice, reflect.Array:
		parts := make([]string, value.Len())
		for i := 0; i < value.Len(); i++ {
			parts[i] = shapeValue(value.Index(i))
		}
		return "[" + strings.Join(parts, ",") + "]"
	case reflect.String:
		return strconv.Quote(value.String())
	case reflect.Bool:
		return strconv.FormatBool(value.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return fmt.Sprintf("%d", value.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return fmt.Sprintf("%d", value.Uint())
	case reflect.Float32, reflect.Float64:
		return fmt.Sprintf("%g", value.Float())
	case reflect.Struct:
		if value.CanAddr() {
			if node, ok := value.Addr().Interface().(ast.Node); ok {
				return shapeNode(node)
			}
		}
		return fmt.Sprintf("%v", value.Interface())
	default:
		if value.CanInterface() {
			return fmt.Sprintf("%v", value.Interface())
		}
		return ""
	}
}

func shapeNode(node ast.Node) string {
	switch typed := node.(type) {
	case *ast.Name:
		return "Name(_," + typed.Ctx.String() + ")"
	case *ast.Attribute:
		return "Attribute(" + shapeValue(reflect.ValueOf(typed.Value)) + ",_," + typed.Ctx.String() + ")"
	case *ast.Constant:
		return "Constant(None)"
	case *ast.Arg:
		return "arg(_," + shapeValue(reflect.ValueOf(typed.Annotation)) + ")"
	case *ast.FunctionDef:
		return shapeFunctionNode(typed, false)
	case *ast.AsyncFunctionDef:
		return shapeFunctionNode(typed, false)
	}
	value := reflect.ValueOf(node)
	if value.Kind() == reflect.Pointer {
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return fmt.Sprintf("%v", node)
	}
	typ := value.Type()
	parts := make([]string, 0, value.NumField())
	for i := 0; i < value.NumField(); i++ {
		field := typ.Field(i)
		if field.Name == "Base" && field.Type == astBaseType {
			continue
		}
		parts = append(parts, shapeValue(value.Field(i)))
	}
	return typ.Name() + "(" + strings.Join(parts, ",") + ")"
}

func shapeFunctionNode(fn ast.Node, outer bool) string {
	args, body, returns := functionParts(fn)
	returnsText := "None"
	if !outer {
		returnsText = shapeValue(reflect.ValueOf(returns))
	}
	return "FunctionDef(" + shapeArgs(args, outer) + "," +
		shapeSlice(body) + "," + returnsText + ")"
}
