// Package gaps is the gap check behind cmd/oracle-gaps: it mutates the
// production code that oracles own and reports every mutant that no law
// rejects.
package gaps

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Package is one package of the module, as go list reports it.
type Package struct {
	ImportPath   string
	Dir          string
	GoFiles      []string
	TestGoFiles  []string
	XTestGoFiles []string
}

// Oracle is one oracle.Property found statically in an oracle test file.
type Oracle struct {
	ID       string
	Owns     []string
	TestFunc string   // the Test function that calls oracle.Run
	TestPkg  *Package // the package the test file belongs to
	File     string   // the oracle test file
	Line     int
}

// Owner is a resolved Owns entry: a whole package, or one function in it.
type Owner struct {
	Pkg  *Package
	Func string // "" for the whole package; "Name", "T.Name" or "(*T).Name"
}

// listPackages runs go list in dir.
func listPackages(dir string, patterns []string) ([]*Package, error) {
	args := append([]string{"list", "-e", "-json=ImportPath,Dir,GoFiles,TestGoFiles,XTestGoFiles"}, patterns...)
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %v\n%s", err, stderr.String())
	}
	var pkgs []*Package
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p Package
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("go list output: %w", err)
		}
		pkgs = append(pkgs, &p)
	}
	return pkgs, nil
}

// discover finds the oracles in the oracle test files (*_oracle_test.go) of
// pkgs. Owns and ID must be literals, as the gap check reads them statically.
func discover(pkgs []*Package) ([]*Oracle, []error) {
	var oracles []*Oracle
	var errs []error
	for _, pkg := range pkgs {
		for _, name := range slices.Concat(pkg.TestGoFiles, pkg.XTestGoFiles) {
			if !strings.HasSuffix(name, "_oracle_test.go") {
				continue
			}
			path := filepath.Join(pkg.Dir, name)
			found, err := discoverFile(path)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			for _, o := range found {
				o.TestPkg = pkg
				oracles = append(oracles, o)
			}
		}
	}
	return oracles, errs
}

func discoverFile(path string) ([]*Oracle, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var out []*Oracle
	var errs []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "Test") {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok || !isPropertyType(lit.Type) {
				return true
			}
			o := &Oracle{TestFunc: fn.Name.Name, File: path, Line: fset.Position(lit.Pos()).Line}
			for _, elt := range lit.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				key, _ := kv.Key.(*ast.Ident)
				if key == nil {
					continue
				}
				switch key.Name {
				case "ID":
					o.ID, _ = stringLit(kv.Value)
				case "Owns":
					owns, ok := stringList(kv.Value)
					if !ok {
						errs = append(errs, fmt.Sprintf("%s:%d: Owns must be a literal list of string literals", path, o.Line))
					}
					o.Owns = owns
				}
			}
			if o.ID == "" {
				errs = append(errs, fmt.Sprintf("%s:%d: the property's ID must be a string literal", path, o.Line))
				return true
			}
			out = append(out, o)
			return true
		})
	}
	if len(errs) > 0 {
		return out, fmt.Errorf("%s", strings.Join(errs, "\n"))
	}
	return out, nil
}

// isPropertyType matches oracle.Property[...] (with any import name).
func isPropertyType(e ast.Expr) bool {
	switch t := e.(type) {
	case *ast.IndexListExpr:
		e = t.X
	case *ast.IndexExpr:
		e = t.X
	default:
		return false
	}
	sel, ok := e.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "Property"
}

func stringLit(e ast.Expr) (string, bool) {
	b, ok := e.(*ast.BasicLit)
	if !ok || b.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(b.Value)
	return s, err == nil
}

func stringList(e ast.Expr) ([]string, bool) {
	lit, ok := e.(*ast.CompositeLit)
	if !ok {
		return nil, false
	}
	var out []string
	for _, elt := range lit.Elts {
		s, ok := stringLit(elt)
		if !ok {
			return out, false
		}
		out = append(out, s)
	}
	return out, true
}

// resolveOwner matches an Owns entry against the module's packages: the
// longest import path that is the entry, or the entry's prefix followed by
// "." and a function name.
func resolveOwner(entry string, byPath map[string]*Package) (Owner, error) {
	if p, ok := byPath[entry]; ok {
		return Owner{Pkg: p}, nil
	}
	best := ""
	for path := range byPath {
		if strings.HasPrefix(entry, path+".") && len(path) > len(best) {
			best = path
		}
	}
	if best == "" {
		return Owner{}, fmt.Errorf("Owns entry %q names no package of the module", entry)
	}
	fn := strings.TrimPrefix(entry, best+".")
	return Owner{Pkg: byPath[best], Func: fn}, nil
}
