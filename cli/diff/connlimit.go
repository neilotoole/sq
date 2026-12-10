package diff

import (
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// dataConcurrency returns the maximum number of differs that a diff with
// --data of src1 and src2 can run at once, given concurrency, the configured
// maximum (see [Config.Concurrency]). The result follows the same convention:
// zero means sequential execution, and a negative value means no limit.
//
// A table data diff runs a query on each side at once, and each query holds
// its connection until the query finishes. A query can't finish before the
// diff reads its records, and the diff reads both sides in step, so each
// table diff needs both of its connections at the same time. If a source's
// connections are limited by conn.max-open, table diffs that each hold one
// connection, and wait for another, can use up a source's connections, and
// wait forever. So the diff runs only as many differs at once as every table
// diff can get both its connections for: up to conn.max-open, or half of
// conn.max-open if src1 and src2 are the same source, whose table diffs take
// two connections from it. The other differs, such as the schema diff, hold a
// connection only briefly, so they don't need one reserved.
//
// If src1 and src2 are the same source, and its conn.max-open is 1, a table
// data diff can never get its two connections, and an error is returned.
//
// isSQL reports whether a source's driver is a SQL driver: see connMaxOpen.
func dataConcurrency(concurrency int, isSQL func(*source.Source) bool, src1, src2 *source.Source) (int, error) {
	max1, max2 := connMaxOpen(isSQL, src1), connMaxOpen(isSQL, src2)

	// n is the number of table data diffs that the sources' connections can
	// serve at once. Zero means no limit.
	var n int
	if src1.Handle == src2.Handle {
		if max1 == 1 {
			return 0, errz.Errorf("diff: comparing two tables of %s needs two connections, but its %s is 1",
				src1.Handle, driver.OptConnMaxOpen.Key())
		}
		n = max1 / 2
	} else {
		n = max1
		if max2 > 0 && (n == 0 || max2 < n) {
			n = max2
		}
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
