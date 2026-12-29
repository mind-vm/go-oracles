package pgtemplate_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"sort"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/mind-vm/go-oracles/oracle/pgtemplate"
)

// The tests need a Postgres server with the right to create databases:
//
//	docker run -d --rm -e POSTGRES_PASSWORD=oracle -p 55432:5432 postgres:17-alpine
//	ORACLE_PG_DSN=postgres://postgres:oracle@localhost:55432/postgres?sslmode=disable go test ./oracle/pgtemplate
func setup(t testing.TB) (*pgtemplate.Template, context.Context) {
	t.Helper()
	admin := os.Getenv("ORACLE_PG_DSN")
	if admin == "" {
		t.Skip("ORACLE_PG_DSN is not set")
	}
	db, err := sql.Open("pgx", admin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	dsn := func(name string) string {
		v := *u
		v.Path = "/" + name
		return v.String()
	}
	ctx := context.Background()
	tpl := pgtemplate.New(db, fmt.Sprintf("oracle_tpl_%d", os.Getpid()), dsn)
	err = tpl.Prepare(ctx, func(ctx context.Context, dsn string) error {
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			return err
		}
		defer db.Close()
		_, err = db.ExecContext(ctx, `CREATE TABLE orders (id serial PRIMARY KEY, status text NOT NULL CHECK (status IN ('open','paid','cancelled')))`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tpl.Drop(context.Background()) })
	return tpl, ctx
}

func TestClonesAreIsolated(t *testing.T) {
	tpl, ctx := setup(t)
	count := func(dsn string) int {
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM orders`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	a, dropA, err := tpl.Clone(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer dropA()
	b, dropB, err := tpl.Clone(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer dropB()

	db, err := sql.Open("pgx", a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO orders (status) VALUES ('open')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO orders (status) VALUES ('lost')`); err == nil {
		t.Error("the template's CHECK constraint was not cloned")
	}
	db.Close()

	if got := count(a); got != 1 {
		t.Errorf("clone a has %d orders, want 1", got)
	}
	if got := count(b); got != 0 {
		t.Errorf("clone b has %d orders, want 0: clones share state", got)
	}
	if err := dropA(); err != nil {
		t.Fatal(err)
	}
}

// TestCloneCost measures clone plus drop, the per-history cost of the
// template strategy (docs/design.md, "A database per history from a template").
func TestCloneCost(t *testing.T) {
	tpl, ctx := setup(t)
	var ds []time.Duration
	for range 20 {
		start := time.Now()
		_, drop, err := tpl.Clone(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := drop(); err != nil {
			t.Fatal(err)
		}
		ds = append(ds, time.Since(start))
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	t.Logf("clone+drop over %d runs: min %v, median %v, max %v", len(ds), ds[0], ds[len(ds)/2], ds[len(ds)-1])
}
