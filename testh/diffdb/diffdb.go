// Package diffdb checks that a test leaves a database as it found it.
//
// A Checker snapshots the database's tables when it's created. Later,
// typically in test cleanup after the test has dropped its own tables,
// Checker.Verify takes a second snapshot, compares the two, and fails the
// test if:
//
//   - A tracked table was added or removed, or its row count changed. A
//     table is tracked unless Config.Ignore excludes it.
//   - A table that the test created (as reported by Config.Created) still
//     exists.
//
// The package doesn't read the database itself: the caller supplies a
// Config.Snapshot function that lists the tables and their row counts.
// This keeps diffdb independent of any particular driver or schema
// library.
//
// See README.md for usage, including how sq's test harness wires it up.
package diffdb

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/stretchr/testify/assert"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Table is a table in a snapshot.
type Table struct {
	// Name is the table's name.
	Name string

	// RowCount is the number of rows in the table, or -1 if it's unknown.
	RowCount int64
}

// SnapshotFunc returns the database's tables at the time it's called.
type SnapshotFunc func(ctx context.Context) ([]Table, error)

// TestingT is the subset of testing.TB that Checker.Verify uses. Any
// *testing.T or *testing.B satisfies it. It's the same interface as
// testify's assert.TestingT.
type TestingT interface {
	Errorf(format string, args ...any)
}

// Config configures a Checker.
type Config struct {
	// Snapshot returns the database's tables. Required.
	Snapshot SnapshotFunc

	// Ignore reports whether the named table is excluded from the
	// tracked-table comparison. Use it for tables that other tests create
	// and drop on a shared database, so that their churn doesn't fail
	// this test. If nil, every table is tracked.
	Ignore func(name string) bool

	// Created returns the names of the tables the test created. Verify
	// fails for each one that still exists. Names are compared
	// case-insensitively, because some databases (Oracle, for one) store
	// unquoted identifiers in upper case. Created is called once, from
	// Verify. If nil, the check is skipped.
	Created func() []string

	// Name identifies the database in failure messages, for example a
	// source handle. Optional.
	Name string
}

// Checker compares a database's tables before and after a test. Create one
// with New.
type Checker struct {
	before map[string]int64
	cfg    Config
}

// New returns a Checker for the database described by cfg. It takes the
// "before" snapshot immediately, so call it before the test changes the
// database.
func New(ctx context.Context, cfg Config) (*Checker, error) {
	if cfg.Snapshot == nil {
		return nil, errz.New("diffdb: Config.Snapshot is nil")
	}

	c := &Checker{cfg: cfg}
	tbls, err := cfg.Snapshot(ctx)
	if err != nil {
		return nil, errz.Wrapf(err, "%s: before snapshot", c.prefix())
	}
	c.before = c.tracked(tbls)
	return c, nil
}

// Verify takes the "after" snapshot and compares it with the "before"
// snapshot taken by New. It reports each difference via t.Errorf, and
// returns true if there were none.
//
// Verify never calls t.FailNow, so it's safe to call from a cleanup chain:
// a failure doesn't stop the remaining cleanups from running. Call it
// after the test's own tables have been dropped, or the Created check
// fails for tables that were about to be dropped.
func (c *Checker) Verify(ctx context.Context, t TestingT) bool {
	if h, ok := t.(interface{ Helper() }); ok {
		h.Helper()
	}

	tbls, err := c.cfg.Snapshot(ctx)
	if !assert.NoError(t, err, "%s: after snapshot", c.prefix()) {
		return false
	}

	ok := true
	after := c.tracked(tbls)
	beforeNames := slices.Sorted(maps.Keys(c.before))
	afterNames := slices.Sorted(maps.Keys(after))
	if !assert.Equal(t, beforeNames, afterNames,
		"%s: should have the same set of tracked tables before and after", c.prefix()) {
		ok = false
	}

	for _, name := range beforeNames {
		afterCount, exists := after[name]
		if !exists {
			// Already reported by the table-set comparison above.
			continue
		}
		if !assert.Equal(t, c.before[name], afterCount,
			"%s: row count for {%s} is expected to be %d but got %d",
			c.prefix(), name, c.before[name], afterCount) {
			ok = false
		}
	}

	if c.cfg.Created == nil {
		return ok
	}

	present := make(map[string]struct{}, len(tbls))
	for _, tbl := range tbls {
		present[strings.ToLower(tbl.Name)] = struct{}{}
	}
	for _, name := range c.cfg.Created() {
		if _, exists := present[strings.ToLower(name)]; exists {
			assert.Fail(t, "table created by the test still exists",
				"%s: table {%s} was created by this test but still exists", c.prefix(), name)
			ok = false
		}
	}

	return ok
}

// tracked returns a map of table name to row count for the tables in tbls
// that Config.Ignore doesn't exclude.
func (c *Checker) tracked(tbls []Table) map[string]int64 {
	m := make(map[string]int64, len(tbls))
	for _, tbl := range tbls {
		if c.cfg.Ignore != nil && c.cfg.Ignore(tbl.Name) {
			continue
		}
		m[tbl.Name] = tbl.RowCount
	}
	return m
}

// prefix returns the prefix for failure messages: "diffdb" or
// "diffdb: <name>".
func (c *Checker) prefix() string {
	if c.cfg.Name == "" {
		return "diffdb"
	}
	return "diffdb: " + c.cfg.Name
}
