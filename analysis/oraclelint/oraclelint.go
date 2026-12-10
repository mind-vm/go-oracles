// Package oraclelint checks oracles statically, where Go can enforce more
// than review:
//
//   - ORC-001: a property's ID and law (statement, authority, limits) are
//     non-empty literals, and IDs are unique in a package.
//   - Owns is a non-empty literal list of string literals, as the gap check
//     reads it statically.
//   - ORC-002: the model is independent of the code it judges: it lives in
//     its own package or in a model_*.go file and imports no owned package,
//     not even transitively.
//   - The driver does not call the model or the check.
//   - An observed value is data: no pointers, functions, channels or structs
//     with unexported fields.
//   - A literate oracle: the test function that builds the property has a
//     doc comment that states the law and its limits.
//   - Probes: probe.Hit takes a constant state name, and every declared
//     state has a probe.Hit in owned code.
package oraclelint

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
)

const (
	oraclePath = "github.com/mind-vm/go-oracles/oracle"
	probePath  = "github.com/mind-vm/go-oracles/oracle/probe"
)

var Analyzer = &analysis.Analyzer{
	Name:      "oraclelint",
	Doc:       "check oracle properties: law fields, owned code, model independence, driver purity, observed data and probes",
	URL:       "https://github.com/mind-vm/go-oracles/tree/main/analysis/oraclelint",
	Requires:  []*analysis.Analyzer{inspect.Analyzer},
	FactTypes: []analysis.Fact{new(probesFact)},
	Run:       run,
}

// probesFact lists the states a package marks with probe.Hit.
type probesFact struct{ Names []string }

func (*probesFact) AFact()           {}
func (f *probesFact) String() string { return "probes(" + strings.Join(f.Names, ", ") + ")" }

func run(pass *analysis.Pass) (any, error) {
	ins := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)

	// Probes of this package.
	probes := map[string]bool{}
	ins.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
		call := n.(*ast.CallExpr)
		fn := calledFunc(pass, call)
		if fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != probePath || fn.Name() != "Hit" || len(call.Args) != 1 {
			return
		}
		name, ok := constString(pass, call.Args[0])
		if !ok {
			pass.Reportf(call.Args[0].Pos(), "probe.Hit needs a constant state name, so tools can match it to declared states")
			return
		}
		if !strings.HasSuffix(pass.Fset.Position(call.Pos()).Filename, "_test.go") {
			probes[name] = true
		}
	})
	if len(probes) > 0 {
		names := make([]string, 0, len(probes))
		for n := range probes {
			names = append(names, n)
		}
		sort.Strings(names)
		pass.ExportPackageFact(&probesFact{Names: names})
	}

	// Function declarations of this package, by object, for the driver check.
	decls := map[types.Object]*ast.FuncDecl{}
	for _, f := range pass.Files {
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok {
				if obj := pass.TypesInfo.Defs[fd.Name]; obj != nil {
					decls[obj] = fd
				}
			}
		}
	}

	ids := map[string]token.Pos{}
	ins.WithStack([]ast.Node{(*ast.CompositeLit)(nil), (*ast.CallExpr)(nil)}, func(n ast.Node, push bool, stack []ast.Node) bool {
		if !push {
			return true
		}
		switch n := n.(type) {
		case *ast.CompositeLit:
			if isOracleType(pass.TypesInfo.TypeOf(n), "Property") {
				checkProperty(pass, n, stack, decls, ids)
			}
		case *ast.CallExpr:
			checkObserve(pass, n)
		}
		return true
	})
	return nil, nil
}

// checkProperty checks one oracle.Property literal.
func checkProperty(pass *analysis.Pass, lit *ast.CompositeLit, stack []ast.Node, decls map[types.Object]*ast.FuncDecl, ids map[string]token.Pos) {
	fields := map[string]ast.Expr{}
	for _, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			if k, ok := kv.Key.(*ast.Ident); ok {
				fields[k.Name] = kv.Value
			}
		}
	}

	// ORC-001: ID and law.
	id, ok := constString(pass, fields["ID"])
	switch {
	case !ok || id == "":
		pass.Reportf(lit.Pos(), "the property needs a constant, non-empty ID (ORC-001)")
	case ids[id] != token.NoPos:
		pass.Reportf(fields["ID"].Pos(), "oracle ID %q is used twice in this package", id)
	default:
		ids[id] = lit.Pos()
	}
	checkLaw(pass, lit, fields["Law"])

	// Owns, read statically by the gap check.
	owns, ok := stringList(pass, fields["Owns"])
	if !ok || len(owns) == 0 {
		pos := lit.Pos()
		if e := fields["Owns"]; e != nil {
			pos = e.Pos()
		}
		pass.Reportf(pos, "Owns must be a non-empty literal list of string literals: the gap check reads it statically")
	}

	// ORC-002: the model is independent of the owned code.
	modelFn := funcObject(pass, fields["Model"])
	switch m := fields["Model"].(type) {
	case nil:
	case *ast.FuncLit:
		pass.Reportf(m.Pos(), "the model is a function literal next to the driver: move it into its own package or a model_*.go file (ORC-002)")
	default:
		if modelFn != nil {
			checkModel(pass, m, modelFn, owns)
		}
	}

	// The driver does not judge.
	if d := fields["Driver"]; d != nil {
		var body ast.Node
		switch d := d.(type) {
		case *ast.FuncLit:
			body = d.Body
		default:
			if fn := funcObject(pass, d); fn != nil && decls[fn] != nil {
				body = decls[fn].Body
			}
		}
		checkFn := funcObject(pass, fields["Check"])
		if body != nil {
			ast.Inspect(body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch fn := calledFunc(pass, call); {
				case fn == nil:
				case modelFn != nil && fn == modelFn:
					pass.Reportf(call.Pos(), "the driver calls the model: a driver only records observations, it never derives expectations")
				case checkFn != nil && fn == checkFn:
					pass.Reportf(call.Pos(), "the driver calls the check: only the check judges, after the driver has run")
				}
				return true
			})
		}
	}

	// Probes: every declared state is marked in owned code.
	if len(owns) > 0 {
		marked := map[string]bool{}
		for _, f := range pass.AllPackageFacts() {
			pf, ok := f.Fact.(*probesFact)
			if !ok || !ownedBy(f.Package.Path(), owns) {
				continue
			}
			for _, n := range pf.Names {
				marked[n] = true
			}
		}
		for _, field := range []string{"States", "Measured"} {
			states, _ := stringList(pass, fields[field])
			for _, s := range states {
				if !marked[s] {
					pass.Reportf(fields[field].Pos(), "state %q has no probe.Hit(%q) in the owned code, so no history can be shown to enter it (ORC-015)", s, s)
				}
			}
		}
	}

	// A literate oracle: the law and its limits in prose before the code.
	for _, n := range slices.Backward(stack) {
		fd, ok := n.(*ast.FuncDecl)
		if !ok {
			continue
		}
		doc := strings.ToLower(fd.Doc.Text())
		if !strings.Contains(doc, "law") || !strings.Contains(doc, "limits") {
			pass.Reportf(fd.Name.Pos(), "%s builds an oracle but its doc comment does not state the law and its limits: an oracle is a literate program (ORC-003)", fd.Name.Name)
		}
		break
	}
}

func checkLaw(pass *analysis.Pass, prop *ast.CompositeLit, e ast.Expr) {
	lit, ok := e.(*ast.CompositeLit)
	if !ok {
		pos := prop.Pos()
		if e != nil {
			pos = e.Pos()
		}
		pass.Reportf(pos, "the property needs a literal oracle.Law, so its statement, authority and limits are readable in place (ORC-001)")
		return
	}
	fields := map[string]ast.Expr{}
	for _, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			if k, ok := kv.Key.(*ast.Ident); ok {
				fields[k.Name] = kv.Value
			}
		}
	}
	for _, f := range []string{"Statement", "Authority"} {
		if s, ok := constString(pass, fields[f]); !ok || strings.TrimSpace(s) == "" {
			pass.Reportf(lit.Pos(), "Law.%s must be a non-empty constant string (ORC-001)", f)
		}
	}
	if limits, ok := stringList(pass, fields["Limits"]); !ok || len(limits) == 0 || slices.Contains(limits, "") {
		pass.Reportf(lit.Pos(), "Law.Limits must list what the law does not establish, as non-empty constant strings (ORC-001)")
	}
	if fields["Status"] == nil {
		pass.Reportf(lit.Pos(), "Law.Status must be set; only an adopted law runs")
	}
}

// checkModel requires the model to live in its own package or a model_*.go
// file and not to import owned code.
func checkModel(pass *analysis.Pass, at ast.Expr, fn *types.Func, owns []string) {
	pkg := fn.Pkg()
	if pkg == nil {
		return
	}
	if pkg == pass.Pkg {
		file := pass.Fset.File(fn.Pos())
		if file == nil || !strings.HasPrefix(filepath.Base(file.Name()), "model_") {
			pass.Reportf(at.Pos(), "the model %s is declared next to the oracle: move it into its own package or a model_*.go file (ORC-002)", fn.Name())
			return
		}
		for _, f := range pass.Files {
			if pass.Fset.File(f.Pos()) != file {
				continue
			}
			for _, imp := range f.Imports {
				path, _ := strconv.Unquote(imp.Path.Value)
				if ownedBy(path, owns) {
					pass.Reportf(at.Pos(), "the model's file imports %s, which this oracle owns: the model must not use the code it judges (ORC-002)", path)
				}
			}
		}
		return
	}
	if ownedBy(pkg.Path(), owns) {
		pass.Reportf(at.Pos(), "the model %s.%s is part of the code this oracle owns: the model must be independent (ORC-002)", pkg.Name(), fn.Name())
		return
	}
	if path := importsOwned(pkg, owns, map[*types.Package]bool{}); path != nil {
		pass.Reportf(at.Pos(), "the model package %s imports %s, which this oracle owns: the model must not use the code it judges (ORC-002)", pkg.Path(), strings.Join(path, " → "))
	}
}

// importsOwned returns an import chain from pkg to an owned package.
func importsOwned(pkg *types.Package, owns []string, seen map[*types.Package]bool) []string {
	if seen[pkg] {
		return nil
	}
	seen[pkg] = true
	for _, imp := range pkg.Imports() {
		if ownedBy(imp.Path(), owns) {
			return []string{imp.Path()}
		}
		if chain := importsOwned(imp, owns, seen); chain != nil {
			return append([]string{imp.Path()}, chain...)
		}
	}
	return nil
}

// ownedBy reports whether an Owns entry names the package path or one of its
// functions.
func ownedBy(path string, owns []string) bool {
	for _, o := range owns {
		if o == path || strings.HasPrefix(o, path+".") {
			return true
		}
	}
	return false
}

// checkObserve reports an observed value whose static type is not data.
func checkObserve(pass *analysis.Pass, call *ast.CallExpr) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Observe" || len(call.Args) != 2 {
		return
	}
	fn, _ := pass.TypesInfo.Uses[sel.Sel].(*types.Func)
	if fn == nil {
		return
	}
	recv := fn.Signature().Recv()
	if recv == nil || !isOracleType(recv.Type(), "Recorder") {
		return
	}
	t := pass.TypesInfo.TypeOf(call.Args[1])
	if t == nil {
		return
	}
	if reason := notData(t, map[types.Type]bool{}); reason != "" {
		pass.Reportf(call.Args[1].Pos(), "observed value of type %s is not data: %s; observe a copy of the public facts", t, reason)
	}
}

// notData explains why a static type is not data, or returns "". Interface
// types are checked at run time by the recorder.
func notData(t types.Type, seen map[types.Type]bool) string {
	if seen[t] {
		return ""
	}
	seen[t] = true
	switch u := t.Underlying().(type) {
	case *types.Pointer:
		return fmt.Sprintf("%s is a pointer", t)
	case *types.Signature:
		return fmt.Sprintf("%s is a function", t)
	case *types.Chan:
		return fmt.Sprintf("%s is a channel", t)
	case *types.Basic:
		if u.Kind() == types.UnsafePointer || u.Kind() == types.Uintptr {
			return fmt.Sprintf("%s is a raw pointer", t)
		}
	case *types.Slice:
		return notData(u.Elem(), seen)
	case *types.Array:
		return notData(u.Elem(), seen)
	case *types.Map:
		if r := notData(u.Key(), seen); r != "" {
			return r
		}
		return notData(u.Elem(), seen)
	case *types.Struct:
		for f := range u.Fields() {
			if !f.Exported() {
				return fmt.Sprintf("%s has the unexported field %s", t, f.Name())
			}
			if r := notData(f.Type(), seen); r != "" {
				return r
			}
		}
	}
	return ""
}

func isOracleType(t types.Type, name string) bool {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := t.(*types.Named)
	if !ok {
		return false
	}
	obj := n.Origin().Obj()
	return obj.Pkg() != nil && obj.Pkg().Path() == oraclePath && obj.Name() == name
}

func calledFunc(pass *analysis.Pass, call *ast.CallExpr) *types.Func {
	return funcObject(pass, call.Fun)
}

// funcObject returns the function an identifier or selector names.
func funcObject(pass *analysis.Pass, e ast.Expr) *types.Func {
	var id *ast.Ident
	switch e := e.(type) {
	case *ast.Ident:
		id = e
	case *ast.SelectorExpr:
		id = e.Sel
	case *ast.IndexExpr: // a generic function instantiation
		return funcObject(pass, e.X)
	default:
		return nil
	}
	fn, _ := pass.TypesInfo.Uses[id].(*types.Func)
	if fn != nil {
		return fn.Origin()
	}
	return nil
}

func constString(pass *analysis.Pass, e ast.Expr) (string, bool) {
	if e == nil {
		return "", false
	}
	tv, ok := pass.TypesInfo.Types[e]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(tv.Value), true
}

func stringList(pass *analysis.Pass, e ast.Expr) ([]string, bool) {
	lit, ok := e.(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	var out []string
	for _, el := range lit.Elts {
		s, ok := constString(pass, el)
		if !ok {
			return out, false
		}
		out = append(out, s)
	}
	return out, true
}
