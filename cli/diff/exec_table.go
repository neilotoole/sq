package diff

import (
	"context"

	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/source"
)

// ExecTableDiff is the entrypoint to diff two tables, src1.table1 and
// src2.table2.
//
// If differences are found, hasDiffs returns true.
//
// A table that exists in only one of the sources is diffed against an empty
// table. If the table exists in neither source, an error is returned: there's
// nothing to compare, and the diff mustn't pass as finding no differences.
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
	)

	// The metadata cache returns nil metadata, and no error, for a table that
	// doesn't exist. Any other error is left to the differs below, which fetch
	// the same (cached) metadata: the data diff, for one, can proceed without
	// metadata.
	if md1, md2, mdErr := ru.MDCache.TableMetaPair(ctx, td1, td2); mdErr == nil && md1 == nil && md2 == nil {
		return false, errTableNotFoundEither(td1, td2)
	}

	if elems.Schema {
		doc := diffdoc.NewUnifiedDoc(
			diffdoc.Titlef(cfg.Colors, "sq diff --schema %s %s", td1.String(), td2.String()),
			getBufFactory(cfg),
		)
		differs = append(differs, diffdoc.NewDiffer(doc, func(ctx context.Context, _ func(error)) {
			diffTableSchema(ctx, cfg, elems.RowCount, td1, td2, doc)
		}))
	}

	if elems.Data {
		// The tables are named by the user, not listed from source metadata,
		// so a table that isn't found is treated as empty (absent).
		differ := differForTableData(cfg, false, td1, td2, tableListing{})
		differs = append(differs, differ)
	}

	return diffdoc.Execute(ctx, ru.Out, cfg.Concurrency, differs)
}
