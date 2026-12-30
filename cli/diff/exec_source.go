package diff

import (
	"context"

	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/source"
)

// ExecSourceDiff is the entrypoint to diff two sources, handle1 and handle2.
// If differences are found, hasDiffs returns true.
//
// If cfg.Modes compares row counts without the schema, and a table's count is
// unknown, an error is returned, but only after everything else is compared. So
// hasDiffs can be true if err is non-nil. If anything else fails, that error is
// returned instead, and it can stop the diff early.
//
// Contrast with [ExecTableDiff], which diffs two tables.
func ExecSourceDiff(ctx context.Context, cfg *Config, src1, src2 *source.Source) (hasDiffs bool, err error) {
	modes := cfg.Modes

	var dataDiffers []*diffdoc.Differ
	if modes.Data {
		dataDiffers, err = differsForAllTableData(ctx, cfg, src1, src2)
		if err != nil {
			return false, err
		}
	}

	var (
		differs []*diffdoc.Differ
		unknown unknownCounts
	)

	if modes.Overview {
		doc := diffdoc.NewUnifiedDoc(
			diffdoc.Titlef(cfg.Colors, "sq diff --overview %s %s", src1.Handle, src2.Handle),
			getBufFactory(cfg),
		)
		differs = append(differs, diffdoc.NewDiffer(doc, func(ctx context.Context, _ func(error)) {
			diffOverview(ctx, cfg, src1, src2, doc)
		}))
	}

	if modes.DBProperties {
		doc := diffdoc.NewUnifiedDoc(
			diffdoc.Titlef(cfg.Colors, "sq diff --dbprops %s %s", src1.Handle, src2.Handle),
			getBufFactory(cfg),
		)
		differs = append(differs, diffdoc.NewDiffer(doc, func(ctx context.Context, _ func(error)) {
			diffDBProps(ctx, cfg, src1, src2, doc)
		}))
	}

	if modes.Schema || modes.RowCount {
		var tableDiffers []*diffdoc.Differ
		tableDiffers, err = differsForTableMeta(ctx, cfg, src1, src2, &unknown)
		if err != nil {
			return false, err
		}
		differs = append(differs, tableDiffers...)
	}

	hasDiffs, err = diffdoc.Execute(ctx, cfg.Run.Out, cfg.Concurrency, append(differs, dataDiffers...))
	if err != nil {
		return hasDiffs, err
	}
	return hasDiffs, unknown.err()
}
