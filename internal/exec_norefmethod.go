// internal/exec_norefmethod.go
//
// renderTemplate walks a parsed text/template AST and renders it against
// a plain map[string]any, without ever calling (*text/template.Template).
// Execute.
//
// Why: text/template's own executor (text/template/exec.go's evalField)
// resolves ".foo" by checking struct METHODS before falling back to
// fields, via reflect.Value.MethodByName with a name it only knows at
// run time. Go's linker cannot prove which method of which type that
// call could ever target, so once it is reachable at all - which it is
// the moment anything anywhere calls Template.Execute, regardless of
// what data is actually passed - it conservatively keeps every exported
// method of every type that ever flows through an interface{} reachable
// too. In a program that links many otherwise-unrelated per-service API
// clients behind one shared "any" meta parameter (as
// terraform-provider-aws's conns.AWSClient does), that single reachable
// MethodByName call is enough to pull all of them into the final binary.
//
// smarterr's own templates (see any *.smarterr.hcl) only ever do plain
// field/map lookups like {{.foo}} or {{.diag.summary}} and simple
// {{if .foo}}...{{end}} conditionals - never method calls, pipelines
// with multiple commands, template functions, or variable declarations.
// This file implements exactly that subset directly against the parsed
// AST, using reflect.Value.FieldByName (not Method/MethodByName) as a
// fallback for non-map values. FieldByName does not carry the same
// linker-wide cost: struct field metadata is static per type regardless
// of interface use, so it does not trigger the same conservative
// retention.
//
// If a template ever needs a feature outside this subset, renderTemplate
// returns a clear error naming the unsupported construct, rather than
// silently producing different output than text/template would have.
package internal

import (
	"bytes"
	"cmp"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"text/template/parse"
)

// renderTemplate renders tree against dot, writing to buf. tree is a
// template's root ListNode (e.g. (*text/template.Template).Root).
func renderTemplate(buf *bytes.Buffer, tree *parse.ListNode, dot any) error {
	return execList(buf, tree, dot)
}

func execList(buf *bytes.Buffer, list *parse.ListNode, dot any) error {
	if list == nil {
		return nil
	}
	for _, n := range list.Nodes {
		if err := execNode(buf, n, dot); err != nil {
			return err
		}
	}
	return nil
}

func execNode(buf *bytes.Buffer, node parse.Node, dot any) error {
	switch n := node.(type) {
	case *parse.TextNode:
		buf.Write(n.Text)
		return nil
	case *parse.ActionNode:
		v, err := evalPipe(n.Pipe, dot)
		if err != nil {
			return err
		}
		printValue(buf, v)
		return nil
	case *parse.IfNode:
		v, err := evalPipe(n.Pipe, dot)
		if err != nil {
			return err
		}
		if isTrue(v) {
			return execList(buf, n.List, dot)
		}
		return execList(buf, n.ElseList, dot)
	case *parse.WithNode:
		v, err := evalPipe(n.Pipe, dot)
		if err != nil {
			return err
		}
		if isTrue(v) {
			return execList(buf, n.List, v)
		}
		return execList(buf, n.ElseList, dot)
	case *parse.RangeNode:
		v, err := evalPipe(n.Pipe, dot)
		if err != nil {
			return err
		}
		return execRange(buf, n, v, dot)
	default:
		return fmt.Errorf("smarterr: template construct %T is not supported by the non-reflective renderer", node)
	}
}

func execRange(buf *bytes.Buffer, n *parse.RangeNode, v any, dot any) error {
	if v == nil {
		return execList(buf, n.ElseList, dot)
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		if rv.Len() == 0 {
			return execList(buf, n.ElseList, dot)
		}
		for i := range rv.Len() {
			if err := execList(buf, n.List, rv.Index(i).Interface()); err != nil {
				return err
			}
		}
		return nil
	case reflect.Map:
		keys := sortedMapKeys(rv)
		if len(keys) == 0 {
			return execList(buf, n.ElseList, dot)
		}
		for _, k := range keys {
			if err := execList(buf, n.List, rv.MapIndex(k).Interface()); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("smarterr: range over %T is not supported by the non-reflective renderer", v)
	}
}

func evalPipe(pipe *parse.PipeNode, dot any) (any, error) {
	if pipe == nil || len(pipe.Cmds) == 0 {
		return nil, nil
	}
	if len(pipe.Decl) > 0 {
		return nil, fmt.Errorf("smarterr: template variable declarations are not supported by the non-reflective renderer")
	}
	if len(pipe.Cmds) > 1 {
		return nil, fmt.Errorf("smarterr: multi-command template pipelines are not supported by the non-reflective renderer")
	}
	return evalCommand(pipe.Cmds[0], dot)
}

func evalCommand(cmd *parse.CommandNode, dot any) (any, error) {
	if len(cmd.Args) != 1 {
		return nil, fmt.Errorf("smarterr: template functions/multi-argument commands are not supported by the non-reflective renderer")
	}
	return evalArg(cmd.Args[0], dot)
}

func evalArg(arg parse.Node, dot any) (any, error) {
	switch a := arg.(type) {
	case *parse.DotNode:
		return dot, nil
	case *parse.FieldNode:
		return evalFieldPath(dot, a.Ident)
	case *parse.StringNode:
		return a.Text, nil
	case *parse.NumberNode:
		return numberValue(a)
	case *parse.BoolNode:
		return a.True, nil
	default:
		return nil, fmt.Errorf("smarterr: template argument %T is not supported by the non-reflective renderer", arg)
	}
}

// evalFieldPath resolves a dotted field path (e.g. ["diag", "summary"]
// for ".diag.summary") against dot, which may be a map[string]any at
// any level (smarterr's actual usage) or, as a fallback, a struct -
// using field lookup by name, never MethodByName.
//
// A missing map key yields nil. Any other invalid access returns an error.
func evalFieldPath(dot any, idents []string) (any, error) {
	cur := dot
	for _, id := range idents {
		next, err := lookupField(cur, id)
		if err != nil {
			return nil, err
		}
		cur = next
	}
	return cur, nil
}

func lookupField(v any, name string) (any, error) {
	if v == nil {
		return nil, fmt.Errorf("smarterr: nil data evaluating field %q", name)
	}
	if m, ok := v.(map[string]any); ok {
		return m[name], nil
	}
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return nil, fmt.Errorf("smarterr: nil pointer evaluating %s.%s", rv.Type(), name)
		}
		rv = rv.Elem()
	}
	switch rv.Kind() {
	case reflect.Map:
		nameVal := reflect.ValueOf(name)
		if !nameVal.Type().AssignableTo(rv.Type().Key()) {
			return nil, fmt.Errorf("smarterr: can't evaluate field %s in type %s: map key type is %s", name, rv.Type(), rv.Type().Key())
		}
		mv := rv.MapIndex(nameVal)
		if !mv.IsValid() {
			return nil, nil
		}
		if !mv.CanInterface() {
			return nil, fmt.Errorf("smarterr: %s is an unexported map value in type %s", name, rv.Type())
		}
		return mv.Interface(), nil
	case reflect.Struct:
		sf, ok := rv.Type().FieldByName(name)
		if !ok {
			return nil, fmt.Errorf("smarterr: can't evaluate field %s in type %s", name, rv.Type())
		}
		if !sf.IsExported() {
			return nil, fmt.Errorf("smarterr: %s is an unexported field of struct type %s", name, rv.Type())
		}
		fv, err := rv.FieldByIndexErr(sf.Index)
		if err != nil {
			return nil, fmt.Errorf("smarterr: evaluating field %s in type %s: %w", name, rv.Type(), err)
		}
		if !fv.CanInterface() {
			return nil, fmt.Errorf("smarterr: %s is an unexported field of struct type %s", name, rv.Type())
		}
		return fv.Interface(), nil
	default:
		return nil, fmt.Errorf("smarterr: can't evaluate field %s in type %s", name, rv.Type())
	}
}

var (
	errorType       = reflect.TypeFor[error]()
	fmtStringerType = reflect.TypeFor[fmt.Stringer]()
)

func implementsPrinter(t reflect.Type) bool {
	return t.Implements(errorType) || t.Implements(fmtStringerType)
}

// printValue writes v the way text/template prints an action result.
//
// Plain pointers are dereferenced, error and fmt.Stringer values keep
// their own formatting, and nil prints as "<no value>".
func printValue(buf *bytes.Buffer, v any) {
	if v == nil {
		buf.WriteString("<no value>")
		return
	}
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer && !rv.IsNil() && !implementsPrinter(rv.Type()) {
		rv = rv.Elem()
	}
	if !implementsPrinter(rv.Type()) && rv.CanAddr() && implementsPrinter(reflect.PointerTo(rv.Type())) {
		rv = rv.Addr()
	}
	if !rv.CanInterface() {
		fmt.Fprint(buf, v)
		return
	}
	fmt.Fprint(buf, rv.Interface())
}

// numberValue returns the Go value text/template gives a bare number literal.
func numberValue(n *parse.NumberNode) (any, error) {
	switch {
	case n.IsComplex:
		return n.Complex128, nil
	case n.IsFloat && !isHexInt(n.Text) && !isRuneInt(n.Text) && strings.ContainsAny(n.Text, ".eEpP"):
		return n.Float64, nil
	case n.IsInt:
		if int64(int(n.Int64)) != n.Int64 {
			return nil, fmt.Errorf("smarterr: %s overflows int", n.Text)
		}
		return int(n.Int64), nil
	case n.IsUint:
		return nil, fmt.Errorf("smarterr: %s overflows int", n.Text)
	default:
		return nil, fmt.Errorf("smarterr: invalid number literal %q", n.Text)
	}
}

func isRuneInt(s string) bool {
	return len(s) > 0 && s[0] == '\''
}

func isHexInt(s string) bool {
	return len(s) > 2 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X') && !strings.ContainsAny(s, "pP")
}

// sortedMapKeys returns the keys of map rv in the order text/template ranges
// over them: sorted for ordered basic key types, unspecified otherwise.
func sortedMapKeys(rv reflect.Value) []reflect.Value {
	keys := rv.MapKeys()
	if len(keys) < 2 {
		return keys
	}
	switch keys[0].Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		slices.SortFunc(keys, func(a, b reflect.Value) int { return cmp.Compare(a.Int(), b.Int()) })
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		slices.SortFunc(keys, func(a, b reflect.Value) int { return cmp.Compare(a.Uint(), b.Uint()) })
	case reflect.Float32, reflect.Float64:
		slices.SortFunc(keys, func(a, b reflect.Value) int { return cmp.Compare(a.Float(), b.Float()) })
	case reflect.String:
		slices.SortFunc(keys, func(a, b reflect.Value) int { return cmp.Compare(a.String(), b.String()) })
	}
	return keys
}

// isTrue mirrors text/template's own truth test (text/template/exec.go's
// IsTrue): false for the zero value of its type, true otherwise.
func isTrue(v any) bool {
	if v == nil {
		return false
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return rv.Len() > 0
	case reflect.Bool:
		return rv.Bool()
	case reflect.Complex64, reflect.Complex128:
		return rv.Complex() != 0
	case reflect.Float32, reflect.Float64:
		return rv.Float() != 0
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int() != 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return rv.Uint() != 0
	case reflect.Chan, reflect.Func, reflect.Pointer, reflect.Interface:
		return !rv.IsNil()
	default:
		return true
	}
}
