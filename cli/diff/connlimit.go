package diff

import (
	"context"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// dataConcurrency returns the maximum number of table pairs whose data can be
// streamed concurrently for src1 and src2, given the configured [Config.Concurrency].
// The result follows the same convention: zero means sequential execution, and
// a negative value means no limit.
//
// A table data diff runs a query on each side at once, and each query holds
// its connection until the query finishes. A query can't finish before the
// diff reads its records, and the diff reads both sides in step, so each
// table diff needs both connections at the same time. If both pools have a
// connection limit, table diffs that each hold one connection and wait for
// another can fill both pools and wait forever. The lower limit bounds how
// many pairs may stream. When both reads share a pool, each pair needs two
// connections from it. A single bounded pool among two distinct pools can
// limit its own queries without making the pairs wait on each other.
//
// If src1 and src2 are the same source, and its conn.max-open is 1, the
// result is zero with an error. A caller can still run a one-sided diff if
// [probeMissingTable] finds a side whose data query cannot start.
//
// isSQL reports whether a source's driver is a SQL driver: see connMaxOpen.
func dataConcurrency(concurrency int, isSQL func(*source.Source) bool, src1, src2 *source.Source) (int, error) {
	max1, max2 := connMaxOpen(isSQL, src1), connMaxOpen(isSQL, src2)

	// n is the number of table data diffs that the sources' connections can
	// serve at once. Zero means no limit.
	var n int
	if src1.Handle == src2.Handle {
		if max1 == 1 {
			return 0, errz.Errorf("comparing tables of %s needs two connections, but its %s is 1",
				src1.Handle, driver.OptConnMaxOpen.Key())
		}
		n = max1 / 2
	} else if max1 > 0 && max2 > 0 {
		n = min(max1, max2)
	}

	switch {
	case n <= 0:
		return concurrency, nil
	case concurrency < 0:
		return n, nil
	default:
		return min(concurrency, n), nil
	}
}

// probeMissingTable checks for a missing side before a one-connection diff.
// A catalog miss alone leaves open the possibility of a queryable relation
// such as SQLite's sqlite_schema. Read no rows so the probe can release its
// connection before the data diff starts. Save a not-found error for the
// data differ to classify if it does not identify the requested table.
func probeMissingTable(ctx context.Context, cfg *Config, td1, td2 source.Table, listed *tableListing) (bool, error) {
	for _, candidate := range []struct {
		listing *sideListing
		table   source.Table
	}{{listed.left, td1}, {listed.right, td2}} {
		qc := cfg.newDataQueryContext(nil)
		// Use a false predicate because some databases require a positive
		// count in their row limit clause.
		_, hasRow, err := probeQuery(ctx, qc, dataQuery(candidate.table, nil)+" | where(1 == 0)")
		if err == nil || hasRow {
			continue
		}
		nfe, ok := errz.As[*driver.NotExistError](err)
		if !ok {
			return false, err
		}
		if notExistNamesTable(nfe, candidate.table) {
			candidate.listing.confirmedMissing = true
		} else {
			candidate.listing.probeErr = err
			listed.probe = &probeVerification{
				side:  candidate.listing,
				ready: make(chan struct{}),
				done:  make(chan struct{}),
				table: candidate.table,
			}
		}
		return true, nil
	}
	return false, nil
}

// connMaxOpen returns the conn.max-open limit of the pool that queries of src
// use. Zero means no limit.
//
// Each SQL driver passes src.Options to [driver.ConfigureDB], which applies
// the limit, so a conn.max-open set only in base config doesn't limit the
// pool, and isn't counted here either: see #1687, whose fix must update this
// too. A document source, such as CSV, is queried through a separate cache
// database, which src's conn.max-open doesn't limit, so it isn't counted
// either.
func connMaxOpen(isSQL func(*source.Source) bool, src *source.Source) int {
	if !isSQL(src) {
		return 0
	}
	return max(driver.OptConnMaxOpen.Get(src.Options), 0)
}
