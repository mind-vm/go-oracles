package gaps

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Mutant is one small change to owned production code.
type Mutant struct {
	ID          int      `json:"id"`
	Pkg         string   `json:"package"`
	File        string   `json:"file"`
	Line        int      `json:"line"`
	Col         int      `json:"col"`
	Func        string   `json:"func"`
	Operator    string   `json:"operator"`
	Original    string   `json:"original"`    // the changed source line
	Replacement string   `json:"replacement"` // the line after the change
	Owners      []string `json:"owners"`      // IDs of the oracles that own the code

	start, end int // byte range replaced in the file
	repl       string
}

// apply returns the file's source with the mutation applied.
func (m *Mutant) apply(src []byte) []byte {
	out := make([]byte, 0, len(src)+len(m.repl))
	out = append(out, src[:m.start]...)
	out = append(out, m.repl...)
	return append(out, src[m.end:]...)
}

// The operator swaps.
var (
	binarySwaps = map[token.Token]token.Token{
		token.LSS: token.LEQ, token.LEQ: token.LSS,
		token.GTR: token.GEQ, token.GEQ: token.GTR,
		token.EQL: token.NEQ, token.NEQ: token.EQL,
		token.LAND: token.LOR, token.LOR: token.LAND,
		token.ADD: token.SUB, token.SUB: token.ADD,
		token.MUL: token.QUO, token.QUO: token.MUL,
	}
	operatorNames = map[token.Token]string{
		token.LSS: "comparison", token.LEQ: "comparison", token.GTR: "comparison", token.GEQ: "comparison",
		token.EQL: "equality", token.NEQ: "equality",
		token.LAND: "logical", token.LOR: "logical",
		token.ADD: "arithmetic", token.SUB: "arithmetic", token.MUL: "arithmetic", token.QUO: "arithmetic",
	}
)

// funcName is the name an Owns entry uses for a function declaration:
// "Name", "T.Name" or "(*T).Name".
func funcName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	t := fn.Recv.List[0].Type
	if ix, ok := t.(*ast.IndexExpr); ok {
		t = ix.X
	}
	if ix, ok := t.(*ast.IndexListExpr); ok {
		t = ix.X
	}
	if star, ok := t.(*ast.StarExpr); ok {
		x := star.X
		if ix, ok := x.(*ast.IndexExpr); ok {
			x = ix.X
		}
		if ix, ok := x.(*ast.IndexListExpr); ok {
			x = ix.X
		}
		if id, ok := x.(*ast.Ident); ok {
			return "(*" + id.Name + ")." + fn.Name.Name
		}
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name + "." + fn.Name.Name
	}
	return fn.Name.Name
}

// generate returns the mutants of one package's production files. owners
// maps a function name ("" for the whole package) to the IDs of the oracles
// that own it.
func generate(pkg *Package, owners map[string][]string) ([]*Mutant, error) {
	var out []*Mutant
	for _, name := range pkg.GoFiles {
		path := filepath.Join(pkg.Dir, name)
		src, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := funcName(fn)
			ids := slices.Concat(owners[""], owners[name])
			if len(ids) == 0 {
				continue
			}
			slices.Sort(ids)
			ids = slices.Compact(ids)
			g := &generator{fset: fset, src: src, file: path, pkg: pkg.ImportPath, fn: name, owners: ids}
			g.walk(fn.Body)
			out = append(out, g.out...)
		}
	}
	return out, nil
}

type generator struct {
	fset   *token.FileSet
	src    []byte
	file   string
	pkg    string
	fn     string
	owners []string
	out    []*Mutant
}

func (g *generator) offset(p token.Pos) int { return g.fset.Position(p).Offset }

func (g *generator) text(from, to token.Pos) string {
	return string(g.src[g.offset(from):g.offset(to)])
}

func (g *generator) add(operator string, from, to token.Pos, repl string) {
	start, end := g.offset(from), g.offset(to)
	pos := g.fset.Position(from)
	lineStart := strings.LastIndexByte(string(g.src[:start]), '\n') + 1
	lineEnd := len(g.src)
	if i := strings.IndexByte(string(g.src[end:]), '\n'); i >= 0 {
		lineEnd = end + i
	}
	original := strings.TrimSpace(string(g.src[lineStart:lineEnd]))
	if i := strings.IndexByte(original, '\n'); i >= 0 {
		original = original[:i] + " …"
	}
	replaced := strings.TrimSpace(string(g.src[lineStart:start]) + repl + string(g.src[end:lineEnd]))
	if repl == "" && operator == "remove-lock" {
		replaced = "(lock and deferred unlock removed)"
	} else if repl == "" {
		replaced = "(statement removed)"
		if i := strings.IndexByte(original, '\n'); i >= 0 {
			original = original[:i] + " …"
		}
	}
	g.out = append(g.out, &Mutant{
		Pkg: g.pkg, File: g.file, Line: pos.Line, Col: pos.Column, Func: g.fn,
		Operator: operator, Original: original, Replacement: replaced, Owners: g.owners,
		start: start, end: end, repl: repl,
	})
}

// isProbe reports a call to probe.Hit, which the gap check never mutates.
func isProbe(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := sel.X.(*ast.Ident)
	return ok && x.Name == "probe"
}

func allBlank(es []ast.Expr) bool {
	for _, e := range es {
		if id, ok := e.(*ast.Ident); !ok || id.Name != "_" {
			return false
		}
	}
	return true
}

func isStringLit(e ast.Expr) bool {
	b, ok := e.(*ast.BasicLit)
	return ok && b.Kind == token.STRING
}

// lockCall returns the receiver text of a statement x.Lock() or x.RLock(),
// or of defer x.Unlock() or defer x.RUnlock().
func (g *generator) lockCall(stmt ast.Stmt, names ...string) string {
	var call *ast.CallExpr
	switch s := stmt.(type) {
	case *ast.ExprStmt:
		call, _ = s.X.(*ast.CallExpr)
	case *ast.DeferStmt:
		call = s.Call
	}
	if call == nil || len(call.Args) > 0 {
		return ""
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !slices.Contains(names, sel.Sel.Name) {
		return ""
	}
	return g.text(sel.X.Pos(), sel.X.End())
}

func (g *generator) walk(body ast.Node) {
	// Removing only Lock leaves a deferred Unlock of an unlocked mutex, a
	// fatal error no law can judge; the pair is removed together instead,
	// which leaves a data race.
	locks := map[ast.Stmt]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		block, ok := n.(*ast.BlockStmt)
		if !ok {
			return true
		}
		for i := 0; i+1 < len(block.List); i++ {
			lock, unlock := block.List[i], block.List[i+1]
			if _, isDefer := unlock.(*ast.DeferStmt); !isDefer {
				continue
			}
			if x := g.lockCall(lock, "Lock", "RLock"); x != "" && x == g.lockCall(unlock, "Unlock", "RUnlock") {
				locks[lock] = true
				g.add("remove-lock", lock.Pos(), unlock.End(), "")
			}
		}
		return true
	})
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BinaryExpr:
			if to, ok := binarySwaps[n.Op]; ok {
				// "+" on a string literal is concatenation; "-" would not compile.
				if n.Op == token.ADD && (isStringLit(n.X) || isStringLit(n.Y)) {
					break
				}
				g.add(operatorNames[n.Op], n.OpPos, n.OpPos+token.Pos(len(n.Op.String())), to.String())
			}
		case *ast.IfStmt:
			g.add("negate-condition", n.Cond.Pos(), n.Cond.End(), "!("+g.text(n.Cond.Pos(), n.Cond.End())+")")
		case *ast.Ident:
			switch n.Name {
			case "true":
				g.add("boolean", n.Pos(), n.End(), "false")
			case "false":
				g.add("boolean", n.Pos(), n.End(), "true")
			}
		case *ast.BasicLit:
			if n.Kind == token.INT {
				if v, err := strconv.ParseInt(n.Value, 0, 64); err == nil {
					g.add("constant", n.Pos(), n.End(), strconv.FormatInt(v+1, 10))
				}
			}
		case *ast.ExprStmt:
			if call, ok := n.X.(*ast.CallExpr); ok {
				if isProbe(call) {
					return false
				}
				// A Lock without its pair is never removed alone: the Unlock
				// that follows would be a fatal error of the runtime in every
				// run that reaches it, not a behavior a law could judge.
				if !locks[n] && g.lockCall(n, "Lock", "RLock") == "" {
					g.add("remove-call", n.Pos(), n.End(), "")
				}
			}
		case *ast.AssignStmt:
			if n.Tok != token.DEFINE && !allBlank(n.Lhs) {
				g.add("remove-assignment", n.Pos(), n.End(), "")
			}
		case *ast.IncDecStmt:
			g.add("remove-assignment", n.Pos(), n.End(), "")
		case *ast.ReturnStmt:
			for _, r := range n.Results {
				if id, ok := r.(*ast.Ident); ok && id.Name == "err" {
					g.add("drop-error", id.Pos(), id.End(), "nil")
				}
			}
		case *ast.SelectorExpr:
			if x, ok := n.X.(*ast.Ident); ok && x.Name == "http" && strings.HasPrefix(n.Sel.Name, "Status") && n.Sel.Name != "StatusText" {
				to := "StatusOK"
				if n.Sel.Name == "StatusOK" {
					to = "StatusInternalServerError"
				}
				g.add("http-status", n.Sel.Pos(), n.Sel.End(), to)
			}
		}
		return true
	})
}

func (m *Mutant) describe(root string) string {
	return fmt.Sprintf("#%d %s:%d %s: %s → %s", m.ID, rel(root, m.File), m.Line, m.Operator, m.Original, m.Replacement)
}
