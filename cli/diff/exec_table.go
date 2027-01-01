package diff

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// ExecTableDiff is the entrypoint to diff two tables, src1.table1 and
// src2.table2.
//
// If differences are found, hasDiffs returns true.
//
// A table that exists in only one of the sources is diffed against an empty
// table. A table that isn't found is taken not to exist if the not-found error
// names it, or else if its source's table names don't include it. If the
// table exists in neither source, an error is returned: there's nothing to
// compare, and the diff mustn't pass as finding no differences. Likewise, if a
// table is listed by its source's metadata, but its data query or its table
// metadata fails as not found, an error is returned. The same applies if a
// table isn't found, the not-found error doesn't name it, and its source's
// table names couldn't be fetched to tell whether the table is absent.
//
// An unknown row count is handled as in [ExecSourceDiff].
//
// Contrast with [ExecSourceDiff], which diffs two sources.
func ExecTableDiff(ctx context.Context, cfg *Config, src1 *source.Source, table1 string,
	src2 *source.Source, table2 string,
) (hasDiffs bool, err error) {
	var (
		ru      = cfg.Run
		elems   = cfg.Modes
		td1     = source.Table{Handle: src1.Handle, Name: table1}
		td2     = source.Table{Handle: src2.Handle, Name: table2}
		differs []*diffdoc.Differ
		unknown unknownCounts
	)

	listed := tableListingPair(cfg, src1, table1, src2, table2)
	// There is only one data differ. Check whether a shared pool can serve
	// both reads, then let the schema and data differs run concurrently.
	if elems.Data && src1.Handle == src2.Handle {
		_, pool, poolErr := cfg.readPool(ctx, src1)
		if poolErr != nil {
			return false, poolErr
		}
		if pool.maxOpen == 1 {
			// With one available connection, probe for a side whose read
			// fails before starting the other side's stream.
			missing, probeErr := probeMissingTable(ctx, cfg, td1, td2, &listed)
			if probeErr != nil {
				return false, probeErr
			}
			if !missing {
				return false, errNeedsTwoConnections(src1.Handle)
			}
		}
	}

	// Without a data diff, no data query runs, so check here that the table
	// exists in at least one source, and that each side's table either
	// has metadata or is absent. The metadata cache returns no metadata, and
	// no error, for a table that isn't found, with the not-found error in the
	// result (see [metaAbsent]). Any other error is returned here:
	// fetching the pair again in the differs below would retry a fetch that
	// the failure canceled, and wait for it.
	//
	// With a data diff, the data queries decide instead (see diffTableData),
	// because a relation can be queryable without table metadata: SQLite's
	// sqlite_schema, for example.
	if !elems.Data {
		r1, r2, mdErr := ru.MDCache.TableMetaPair(ctx, td1, td2, cfg.metadataOpts())
		if mdErr != nil {
			return false, mdErr
		}
		if metaAbsent(ctx, r1, td1, listed.left) && metaAbsent(ctx, r2, td2, listed.right) {
			return false, errTableNotFoundEither(td1, td2)
		}
		if r1.Meta == nil {
			if err = errTableNoMeta(ctx, td1, r1.NotExist, listed.left); err != nil {
				return false, err
			}
		}
		if r2.Meta == nil {
			if err = errTableNoMeta(ctx, td2, r2.NotExist, listed.right); err != nil {
				return false, err
			}
		}
	}

	if elems.Schema || elems.RowCount {
		title := "sq diff --schema %s %s"
		if !elems.Schema {
			title = "sq diff --counts %s %s"
		}
		doc := diffdoc.NewUnifiedDoc(
			diffdoc.Titlef(cfg.Colors, title, td1.String(), td2.String()),
			getBufFactory(cfg),
		)
		differs = append(differs, diffdoc.NewDiffer(doc, func(ctx context.Context, cancel func(error)) {
			var wg sync.WaitGroup
			defer wg.Wait()
			listed.probe.start(ctx, &wg, cancel)
			diffTableMeta(ctx, cfg, td1, td2, listed, &unknown, doc)
		}))
	}

	if elems.Data {
		differ := differForTableData(cfg, false, td1, td2, listed, nil)
		differs = append(differs, differ)
	}

	hasDiffs, err = diffdoc.Execute(ctx, ru.Out, cfg.Concurrency, differs)
	if err != nil {
		return hasDiffs, err
	}
	return hasDiffs, unknown.err()
}

// tableListingPair returns what src1's metadata says about table1, and what
// src2's says about table2. Neither is fetched yet: each side fetches its
// source's table names the first time it's needed, so that a diff of tables
// that are found and have metadata never fetches them. Each side is fetched
// separately: if the fetch fails for one source, that side is
// [listingUnknown], with the error from the fetch, and the other side is still
// determined from its source's table names.
//
// A name is matched the way a query against the source resolves it: see
// [tableNameListed].
func tableListingPair(cfg *Config, src1 *source.Source, table1 string,
	src2 *source.Source, table2 string,
) tableListing {
	return tableListing{
		left:  newSideListing(cfg, src1, table1),
		right: newSideListing(cfg, src2, table2),
	}
}

// newSideListing returns a [sideListing] that fetches what src's metadata
// says about table the first time it's needed, with the context of the
// differ that needs it.
func newSideListing(cfg *Config, src *source.Source, table string) *sideListing {
	return &sideListing{fetch: func(ctx context.Context, allowPeer func()) (listing, error) {
		return tableListingOf(ctx, cfg, src, table, allowPeer)
	}}
}

// tableListingOf reports what src's metadata says about table: see
// [tableListingPair]. If src's table names can't be fetched, it returns
// [listingUnknown] and the error.
func tableListingOf(ctx context.Context, cfg *Config, src *source.Source, table string,
	allowPeer func(),
) (listing, error) {
	names, err := cfg.tableNames(ctx, src.Handle, allowPeer)
	if err != nil {
		lg.FromContext(ctx).Warn("Diff: could not fetch table names; table listing is unknown",
			lga.Src, src.Handle, lga.Table, table, lga.Err, err)
		return listingUnknown, err
	}
	if tableNameListed(src.Type(), names, table) {
		return listingPresent, nil
	}
	return listingAbsent, nil
}

// tableNameListed reports whether names, the table names of a source of driver
// type typ, include table, matched the way a query against the source
// resolves it. On SQLite, rqlite, DuckDB and Databricks, the match ignores
// ASCII case (see [foldsTableNameCase]). sq's Oracle driver uppercases a table name in a
// query, so "actor" queries ACTOR, and the match is against the uppercased
// name. Elsewhere, the name must match exactly.
func tableNameListed(typ drivertype.Type, names []string, table string) bool {
	switch {
	case foldsTableNameCase(typ):
		return containsFoldASCII(names, table)
	case typ == drivertype.Oracle:
		return slices.Contains(names, strings.ToUpper(table))
	default:
		return slices.Contains(names, table)
	}
}

// foldsTableNameCase reports whether the engine of driver type typ resolves a
// table name ignoring ASCII case, even when the name is quoted. SQLite, rqlite
// and DuckDB do, so "broken" names a listed view "Broken", and a table diff
// matches the name against the source's table names ignoring ASCII case (see
// [equalFoldASCII]). Databricks does too: Unity Catalog stores table names in
// lower case, and resolves a quoted name ignoring case, so "ACTOR" names the
// listed table "actor".
//
// Other engines resolve a quoted name exactly (Postgres, Oracle, ClickHouse,
// BigQuery), or depend on server configuration (MySQL, SQL Server), so the name must
// match a listed name exactly. Otherwise, on Postgres, "ACTOR" would match a
// listed "actor", although no table "ACTOR" exists, and diffing it would be
// reported as an error rather than as a missing table. On Oracle, the name
// matched is the uppercased name that sq queries: see [tableNameListed].
func foldsTableNameCase(typ drivertype.Type) bool {
	switch typ { //nolint:exhaustive
	case drivertype.SQLite, drivertype.Rqlite, drivertype.DuckDB, drivertype.Databricks:
		return true
	default:
		return false
	}
}

// containsFoldASCII reports whether names contains name, ignoring ASCII case.
func containsFoldASCII(names []string, name string) bool {
	return slices.ContainsFunc(names, func(s string) bool {
		return equalFoldASCII(s, name)
	})
}

// equalFoldASCII reports whether a and b are equal, ignoring case for ASCII
// letters only. Any other byte, including every byte of a non-ASCII rune, must
// match exactly. This is how SQLite and DuckDB compare identifiers, and it
// differs from [strings.EqualFold], which applies Unicode case folding: that
// equates U+212A KELVIN SIGN with "K", which SQLite treats as distinct names.
func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
