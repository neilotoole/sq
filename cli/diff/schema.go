package diff

import (
	"context"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// differsForTableMeta returns a differ for each table that src1 or src2 has.
// Each compares the table's schema, its row count, or both, per cfg.Modes: see
// [diffTableMeta].
func differsForTableMeta(ctx context.Context, cfg *Config, src1, src2 *source.Source,
	unknown *unknownCounts,
) (differs []*diffdoc.Differ, err error) {
	tbls1, tbls2, err := cfg.Run.MDCache.TableNamesPair(ctx, src1, src2)
	if err != nil {
		return nil, err
	}

	tblNames, listings := sourceTableListings(tbls1, tbls2)
	differs = make([]*diffdoc.Differ, 0, len(tblNames))
	title := "sq diff %s %s"
	if !cfg.Modes.Schema {
		title = "sq diff --counts %s %s"
	}

	for i, tblName := range tblNames {
		select {
		case <-ctx.Done():
			return nil, errz.Err(context.Cause(ctx))
		default:
		}

		td1 := source.Table{Handle: src1.Handle, Name: tblName}
		td2 := source.Table{Handle: src2.Handle, Name: tblName}
		listed := listings[i]

		doc := diffdoc.NewUnifiedDoc(
			diffdoc.Titlef(cfg.Colors, title, td1, td2),
			getBufFactory(cfg),
		)
		differs = append(differs, diffdoc.NewDiffer(doc, func(ctx context.Context, _ func(error)) {
			diffTableMeta(ctx, cfg, td1, td2, listed, unknown, doc)
		}))
	}

	return differs, nil
}

// diffTableMeta compares the table metadata of td1 and td2, writing the diff
// to doc, which is sealed before the function returns. If cfg.Modes.Schema is
// true, it compares the schema, with the row counts if cfg.Modes.RowCount is
// also true. Otherwise, it compares only the row counts, or if either count is
// unknown, adds the table to unknown and writes nothing. A table without
// metadata is rendered as empty, so that a table that only one source has
// diffs as all added or all removed. That applies only to a side whose
// not-found error names the table, or whose metadata confirms that the table
// is absent (per listed): otherwise, missing metadata is sealed into doc as an
// error. See [errTableNoMeta].
func diffTableMeta(ctx context.Context, cfg *Config,
	td1, td2 source.Table, listed tableListing, unknown *unknownCounts, doc *diffdoc.UnifiedDoc,
) {
	msg := "Diff table schema "
	if !cfg.Modes.Schema {
		msg = "Diff row counts "
	}
	bar := progress.FromContext(ctx).NewWaiter(msg+td1.String(), progress.OptMemUsage)
	defer bar.Stop()

	var (
		body1, body2 string
		md1, md2     *metadata.Table
		err          error
	)

	defer func() { doc.Seal(err) }()

	r1, r2, err := cfg.Run.MDCache.TableMetaPair(ctx, td1, td2, cfg.metadataOpts())
	if err != nil {
		return
	}
	md1, md2 = r1.Meta, r2.Meta
	if md1 == nil {
		if err = errTableNoMeta(ctx, td1, r1.NotExist, listed.left); err != nil {
			return
		}
	}
	if md2 == nil {
		if err = errTableNoMeta(ctx, td2, r2.NotExist, listed.right); err != nil {
			return
		}
	}

	if cfg.Modes.Schema {
		if body1, body2, err = renderTableMetaPair2YAML(cfg.Modes.RowCount, md1, md2); err != nil {
			return
		}
	} else {
		unknown1, unknown2 := unknown.check(td1, md1), unknown.check(td2, md2)
		if unknown1 || unknown2 {
			return
		}
		body1, body2 = renderRowCount2YAML(md1), renderRowCount2YAML(md2)
	}

	unified, err := diffdoc.ComputeUnified(ctx, td1.String(), td2.String(), cfg.Lines, body1, body2)
	bar.Stop()
	if err != nil {
		return
	}

	_, err = io.Copy(doc, diffdoc.NewColorizer(ctx, cfg.Colors, strings.NewReader(unified)))
}

// unknownCounts collects the tables whose row counts are unknown (-1, see
// [metadata.Table.RowCount]) in a diff of row counts without the schema. Such a
// table can't be compared, and the diff mustn't pass as finding no differences.
// But if its differ failed, that would cancel the other differs, and could hide
// the differences that they find. So the differ adds the table here instead, and
// after all the differs are done, the diff returns [unknownCounts.err]. The zero
// value is ready to use, and it's safe for concurrent use.
type unknownCounts struct {
	tables map[string]struct{}
	mu     sync.Mutex
}

// check reports whether the row count of td, whose metadata is md, is unknown,
// and if so, adds the table to u. If md is nil, td is absent from its source, and
// its count isn't unknown. The table is added by its name in md, because td's
// name can differ in case, and the two sides of the diff can be the same table.
func (u *unknownCounts) check(td source.Table, md *metadata.Table) bool {
	if md == nil || md.RowCount >= 0 {
		return false
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	if u.tables == nil {
		u.tables = make(map[string]struct{})
	}
	u.tables[source.Table{Handle: td.Handle, Name: md.Name}.String()] = struct{}{}
	return true
}

// err returns an error that lists the tables in u, or nil if there are none.
func (u *unknownCounts) err() error {
	u.mu.Lock()
	defer u.mu.Unlock()

	names := slices.Sorted(maps.Keys(u.tables))
	switch len(names) {
	case 0:
		return nil
	case 1:
		return errz.Errorf("row count is unknown for table %s", names[0])
	default:
		return errz.Errorf("row count is unknown for %d tables: %s", len(names), strings.Join(names, ", "))
	}
}
