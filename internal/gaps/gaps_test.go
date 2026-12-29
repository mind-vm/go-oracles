package gaps

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeFile(t *testing.T, dir, name, src string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDiscoverFile(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "x_oracle_test.go", `package x_test

import o "example.com/oracle"

func TestOracle(t *testing.T) {
	o.Run(t, o.Property[int, int, o.Trace]{
		ID:   "x.law",
		Owns: []string{"example.com/x", "example.com/x.(*S).M"},
	})
}

func TestBad(t *testing.T) {
	owns := []string{"example.com/x"}
	o.Run(t, o.Property[int, int, o.Trace]{ID: "x.bad", Owns: owns})
}
`)
	found, err := discoverFile(path)
	if err == nil || !strings.Contains(err.Error(), "Owns must be a literal list") {
		t.Errorf("want an error for a non-literal Owns, got %v", err)
	}
	if len(found) != 2 || found[0].ID != "x.law" || found[0].TestFunc != "TestOracle" ||
		!slices.Equal(found[0].Owns, []string{"example.com/x", "example.com/x.(*S).M"}) {
		t.Fatalf("found %+v", found)
	}
}

func TestResolveOwner(t *testing.T) {
	byPath := map[string]*Package{
		"example.com/app/orders":     {ImportPath: "example.com/app/orders"},
		"example.com/app/orders/api": {ImportPath: "example.com/app/orders/api"},
		"gopkg.in/yaml.v3":           {ImportPath: "gopkg.in/yaml.v3"},
	}
	cases := map[string]Owner{
		"example.com/app/orders":                   {Pkg: byPath["example.com/app/orders"]},
		"example.com/app/orders.(*Service).Cancel": {Pkg: byPath["example.com/app/orders"], Func: "(*Service).Cancel"},
		"example.com/app/orders/api.New":           {Pkg: byPath["example.com/app/orders/api"], Func: "New"},
		"gopkg.in/yaml.v3.Marshal":                 {Pkg: byPath["gopkg.in/yaml.v3"], Func: "Marshal"},
	}
	for entry, want := range cases {
		got, err := resolveOwner(entry, byPath)
		if err != nil || got != want {
			t.Errorf("%s: got %+v, %v", entry, got, err)
		}
	}
	if _, err := resolveOwner("example.com/other", byPath); err == nil {
		t.Error("an unknown package resolved")
	}
}

const prodSrc = `package p

import (
	"net/http"
	"sync"
)

type S struct {
	mu sync.Mutex
	n  int
}

func (s *S) Add(x int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if x < 0 && s.n > 10 {
		return false
	}
	s.n += x + 1
	s.n++
	_ = probe()
	probe.Hit("p.add")
	return true
}

func Status() (int, error) {
	var err error
	return http.StatusConflict, err
}

func (s *S) Get() int {
	s.mu.Lock()
	n := s.n
	s.mu.Unlock()
	return n
}

func Unowned() int { return 1 + 2 }
`

func TestGenerate(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "p.go", prodSrc)
	pkg := &Package{ImportPath: "example.com/p", Dir: dir, GoFiles: []string{"p.go"}}
	ms, err := generate(pkg, map[string][]string{"(*S).Add": {"p.add"}, "Status": {"p.status"}, "(*S).Get": {"p.get"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range ms {
		got = append(got, m.Func+" "+m.Operator+": "+m.Original+" → "+m.Replacement)
		if m.File != path {
			t.Errorf("file %s", m.File)
		}
	}
	want := []string{
		"(*S).Add remove-lock: s.mu.Lock() … → (lock and deferred unlock removed)",
		"(*S).Add negate-condition: if x < 0 && s.n > 10 { → if !(x < 0 && s.n > 10) {",
		"(*S).Add logical: if x < 0 && s.n > 10 { → if x < 0 || s.n > 10 {",
		"(*S).Add comparison: if x < 0 && s.n > 10 { → if x <= 0 && s.n > 10 {",
		"(*S).Add constant: if x < 0 && s.n > 10 { → if x < 1 && s.n > 10 {",
		"(*S).Add comparison: if x < 0 && s.n > 10 { → if x < 0 && s.n >= 10 {",
		"(*S).Add constant: if x < 0 && s.n > 10 { → if x < 0 && s.n > 11 {",
		"(*S).Add boolean: return false → return true",
		"(*S).Add remove-assignment: s.n += x + 1 → (statement removed)",
		"(*S).Add arithmetic: s.n += x + 1 → s.n += x - 1",
		"(*S).Add constant: s.n += x + 1 → s.n += x + 2",
		"(*S).Add remove-assignment: s.n++ → (statement removed)",
		"(*S).Add boolean: return true → return false",
		"Status drop-error: return http.StatusConflict, err → return http.StatusConflict, nil",
		"Status http-status: return http.StatusConflict, err → return http.StatusOK, err",
		// An explicit Lock is never removed alone; its Unlock is.
		"(*S).Get remove-call: s.mu.Unlock() → (statement removed)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("mutants:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	src, _ := os.ReadFile(path)
	lock := ms[0]
	out := string(lock.apply(src))
	out = out[strings.Index(out, "func (s *S) Add"):strings.Index(out, "func Status")]
	if strings.Contains(out, "s.mu.Lock()") || strings.Contains(out, "s.mu.Unlock()") || !strings.Contains(out, "if x < 0") {
		t.Errorf("remove-lock applied wrongly:\n%s", out)
	}
}

func TestCoverageReached(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "c.out", `mode: set
example.com/p/p.go:10.20,12.3 2 1
example.com/p/p.go:12.3,14.4 1 0
example.com/p/p.go:20.1,30.1 5 0
example.com/p/p.go:20.1,30.1 5 1
`)
	cov, err := readCoverage(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		line, col int
		want      bool
	}{
		{11, 1, true},  // in a block that ran
		{13, 1, false}, // in a block that did not run
		{12, 3, false}, // the start of the block that did not run
		{25, 1, true},  // in blocks of which one ran (two test binaries)
		{40, 1, true},  // in no block: tested
	} {
		if got := cov.reached("example.com/p/p.go", c.line, c.col); got != c.want {
			t.Errorf("%d.%d: reached %v, want %v", c.line, c.col, got, c.want)
		}
	}
}

// TestExamples runs the whole gap check on the example oracles. Their known
// gaps are the removed locks (the histories are sequential) and the 500
// branch for unknown errors, which the service never returns.
func TestExamples(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go test once per mutant")
	}
	rep, err := Check(context.Background(), Config{Dir: "../..", Patterns: []string{"./examples/..."}, Out: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Counts[Killed] < 40 {
		t.Errorf("only %d mutants killed: %v", rep.Counts[Killed], rep.Counts)
	}
	for _, r := range rep.Mutants {
		if !r.Kind.IsGap() {
			continue
		}
		known := (r.Kind == Survived && r.Operator == "remove-lock") ||
			(r.Kind == NotReached && strings.Contains(r.Original, `"internal"`))
		if !known {
			t.Errorf("unexpected gap: %s %s (log %s)", r.Kind, r.describe(""), r.Log)
		}
	}
	for _, o := range rep.Oracles {
		if o.Baseline != "pass" {
			t.Errorf("oracle %s is %s at baseline", o.ID, o.Baseline)
		}
	}
}

func TestModuleRootInAWorkspace(t *testing.T) {
	t.Setenv("GOWORK", "")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(dir, m, "pkg"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, m), "go.mod", "module example.com/"+m+"\n\ngo 1.25\n")
	}
	writeFile(t, dir, "go.work", "go 1.25\n\nuse (\n\t./a\n\t./b\n)\n")
	root, module, err := moduleRoot(filepath.Join(dir, "b", "pkg"))
	if err != nil || root != filepath.Join(dir, "b") || module != "example.com/b" {
		t.Errorf("moduleRoot = %q, %q, %v", root, module, err)
	}
	if _, _, err := moduleRoot(t.TempDir()); err == nil {
		t.Error("no error outside a module")
	}
}
