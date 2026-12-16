package diff

import (
	"context"
	"database/sql"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

type poolLimit struct {
	maxOpen  int
	embedded bool
}

// dataConcurrency returns the maximum number of table pairs whose data can be
// streamed concurrently given the configured [Config.Concurrency].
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
// connections from it. An unlimited embedded pool lets its peer limit its own
// queries. A remote pool can have an additional limit on the server or proxy.
//
// If src1 and src2 are the same source, and its conn.max-open is 1, the
// result is zero with an error. A caller can still run a one-sided diff if
// [probeMissingTable] finds a side whose data query cannot start.
func dataConcurrency(concurrency int, handle string, shared bool, left, right poolLimit) (int, error) {
	// n is the number of table data diffs that the sources' connections can
	// serve at once. Zero means no limit.
	var n int
	switch {
	case shared:
		if left.maxOpen == 1 {
			return 0, errNeedsTwoConnections(handle)
		}
		n = left.maxOpen / 2
	case left.embedded && left.maxOpen == 0, right.embedded && right.maxOpen == 0:
		return concurrency, nil
	case left.maxOpen == 0:
		n = right.maxOpen
	case right.maxOpen == 0:
		n = left.maxOpen
	default:
		n = min(left.maxOpen, right.maxOpen)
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

func errNeedsTwoConnections(handle string) error {
	return errz.Errorf("comparing tables of %s needs two connections, but its %s is 1",
		handle, driver.OptConnMaxOpen.Key())
}

// readPool returns the pool a data query will use. For a document source this
// is the pool of its backing database.
func (cfg *Config) readPool(ctx context.Context, src *source.Source) (*sql.DB, poolLimit, error) {
	grip, err := cfg.Run.Grips.Open(ctx, src, driver.ModeReadOnly)
	if err != nil {
		return nil, poolLimit{}, err
	}
	db, err := grip.DB(ctx)
	if err != nil {
		return nil, poolLimit{}, err
	}
	return db, poolLimit{
		maxOpen:  db.Stats().MaxOpenConnections,
		embedded: grip.SQLDriver().DriverMetadata().IsEmbeddedSQL,
	}, nil
}

// probeTable checks whether a relation can be queried without reading its
// rows. A false predicate works on databases that require a positive limit.
func (cfg *Config) probeTable(ctx context.Context, td source.Table) error {
	qc := cfg.newDataQueryContext(nil)
	_, hasRow, err := probeQuery(ctx, qc, dataQuery(td, nil)+" | where(1 == 0)")
	if hasRow {
		return nil
	}
	return err
}

// probeUnlistedSide confirms an unlisted table cannot be queried so the peer
// can stream with just its own connection. A catalog miss can also mean the
// relation is queryable and does not appear in the catalog.
func (cfg *Config) probeUnlistedSide(ctx context.Context, td1, td2 source.Table, listed *tableListing) bool {
	switch {
	case listed.left == listedAbsent && errz.Has[*driver.NotExistError](cfg.probeTable(ctx, td1)):
		listed.left = confirmedAbsent
	case listed.right == listedAbsent && errz.Has[*driver.NotExistError](cfg.probeTable(ctx, td2)):
		listed.right = confirmedAbsent
	default:
		return false
	}
	return true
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
		err := cfg.probeTable(ctx, candidate.table)
		if err == nil {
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
