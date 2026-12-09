package diff

import (
	"context"
	"io"
	"strings"

	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/progress"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

func differsForSchema(ctx context.Context, cfg *Config, showRowCounts bool,
	src1, src2 *source.Source,
) (differs []*diffdoc.Differ, err error) {
	tbls1, tbls2, err := cfg.Run.MDCache.TableNamesPair(ctx, src1, src2)
	if err != nil {
		return nil, err
	}

	tblNames, listings := sourceTableListings(tbls1, tbls2)
	differs = make([]*diffdoc.Differ, 0, len(tblNames))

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
			diffdoc.Titlef(cfg.Colors, "sq diff %s %s", td1, td2),
			getBufFactory(cfg),
		)
		differs = append(differs, diffdoc.NewDiffer(doc, func(ctx context.Context, _ func(error)) {
			diffTableSchema(ctx, cfg, showRowCounts, td1, td2, listed, doc)
		}))
	}

	return differs, nil
}

// diffTableSchema compares the table metadata of td1 and td2, writing the diff
// to doc, which is sealed before the function returns. A table without
// metadata is rendered as empty, so that a table that only one source has
// diffs as all added or all removed. That applies only to a side whose
// not-found error names the table, or whose metadata confirms that the table
// is absent (per listed): otherwise, missing metadata is sealed into doc as an
// error. See [errTableNoMeta].
func diffTableSchema(ctx context.Context, cfg *Config, showRowCounts bool,
	td1, td2 source.Table, listed tableListing, doc *diffdoc.UnifiedDoc,
) {
	bar := progress.FromContext(ctx).NewWaiter("Diff table schema "+td1.String(), progress.OptMemUsage)
	defer bar.Stop()

	var (
		body1, body2 string
		md1, md2     *metadata.Table
		err          error
	)

	defer func() { doc.Seal(err) }()

	r1, r2, err := cfg.Run.MDCache.TableMetaPair(ctx, td1, td2)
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

	if body1, err = renderTableMeta2YAML(showRowCounts, md1); err != nil {
		return
	}
	if body2, err = renderTableMeta2YAML(showRowCounts, md2); err != nil {
		return
	}

	unified, err := diffdoc.ComputeUnified(ctx, td1.String(), td2.String(), cfg.Lines, body1, body2)
	bar.Stop()
	if err != nil {
		return
	}

	_, err = io.Copy(doc, diffdoc.NewColorizer(ctx, cfg.Colors, strings.NewReader(unified)))
}
