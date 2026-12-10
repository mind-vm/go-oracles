// Package pgtemplate gives every history a fresh Postgres database, cloned
// from a migrated template with CREATE DATABASE … TEMPLATE. A history that
// shares state with another is flaky and shrinks badly; a clone costs tens of
// milliseconds and keeps real SQL semantics (constraints, migrations).
//
// The package uses database/sql only; register a driver (pgx, lib/pq) in the
// test binary.
package pgtemplate

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
)

// Template clones databases from one template database.
type Template struct {
	admin *sql.DB
	name  string
	dsn   func(dbname string) string
	n     atomic.Int64
}

// New returns a template named name. admin is a connection to a maintenance
// database (such as "postgres") with the right to create databases; dsn
// returns the connection string of a database by name.
func New(admin *sql.DB, name string, dsn func(dbname string) string) *Template {
	return &Template{admin: admin, name: name, dsn: dsn}
}

// Name is the template database's name.
func (t *Template) Name() string { return t.name }

// Prepare (re)creates the template and runs migrate against it. migrate gets
// the template's connection string and must close its connections before it
// returns, because Postgres cannot clone a database that is in use.
func (t *Template) Prepare(ctx context.Context, migrate func(ctx context.Context, dsn string) error) error {
	if err := t.dropDatabase(ctx, t.name); err != nil {
		return err
	}
	if _, err := t.admin.ExecContext(ctx, "CREATE DATABASE "+quote(t.name)); err != nil {
		return fmt.Errorf("pgtemplate: create template %s: %w", t.name, err)
	}
	if migrate != nil {
		if err := migrate(ctx, t.dsn(t.name)); err != nil {
			return fmt.Errorf("pgtemplate: migrate template %s: %w", t.name, err)
		}
	}
	return nil
}

// Clone creates a fresh database from the template and returns its
// connection string and a drop function. Call drop when the history is done,
// for example with t.Cleanup.
func (t *Template) Clone(ctx context.Context) (dsn string, drop func() error, err error) {
	name := fmt.Sprintf("%s_h%d_%d", t.name, os.Getpid(), t.n.Add(1))
	if _, err := t.admin.ExecContext(ctx, "CREATE DATABASE "+quote(name)+" TEMPLATE "+quote(t.name)); err != nil {
		return "", nil, fmt.Errorf("pgtemplate: clone %s: %w", t.name, err)
	}
	return t.dsn(name), func() error { return t.dropDatabase(context.Background(), name) }, nil
}

// Drop removes the template.
func (t *Template) Drop(ctx context.Context) error { return t.dropDatabase(ctx, t.name) }

func (t *Template) dropDatabase(ctx context.Context, name string) error {
	// WITH (FORCE) ends open connections (Postgres 13+).
	if _, err := t.admin.ExecContext(ctx, "DROP DATABASE IF EXISTS "+quote(name)+" WITH (FORCE)"); err != nil {
		return fmt.Errorf("pgtemplate: drop %s: %w", name, err)
	}
	return nil
}

func quote(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}
