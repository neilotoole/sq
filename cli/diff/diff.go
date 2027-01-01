// Package diff contains sq's diff implementation. There are two package
// entrypoints: ExecSourceDiff and ExecTableDiff.
package diff

import (
	"context"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/driver"
)

// Config contains parameters to control diff behavior.
type Config struct {
	// Run is the main program run.Run instance.
	Run *run.Run

	// Modes specifies what diff modes to use.
	Modes *Modes

	// RecordHunkWriter generates a diff hunk for pairs of records.
	RecordHunkWriter RecordHunkWriter

	// Printing is the output.Printing instance to use when generating diff text.
	Printing *output.Printing

	// Colors is the diff colors to use when generating diff text. It may be
	// modified by the diff package; pass a clone if the original should not be
	// modified.
	Colors *diffdoc.Colors

	// tableNamesFn, if non-nil, fetches a source's table names in place of
	// Run.MDCache. Tests set it to make the fetch fail for one source.
	tableNamesFn func(ctx context.Context, handle string) ([]string, error)

	// Lines specifies the number of lines of context surrounding a diff.
	Lines int

	// HunkMaxSize specifies the maximum number of items in a diff hunk.
	HunkMaxSize int

	// Concurrency specifies the maximum number of concurrent diff executions.
	// Zero indicates sequential execution; a negative values indicates unbounded
	// concurrency.
	Concurrency int

	// StopAfter specifies the number of diffs to execute before stopping.
	StopAfter int
}

// tableNames returns the table names of the source with handle. An independent
// lookup can let the peer start before it returns.
func (cfg *Config) tableNames(ctx context.Context, handle string, allowPeer func()) ([]string, error) {
	if cfg.tableNamesFn != nil {
		if allowPeer != nil {
			allowPeer()
		}
		return cfg.tableNamesFn(ctx, handle)
	}
	return cfg.Run.MDCache.TableNames(ctx, handle)
}

// metadataOpts returns what to leave out of a table's metadata, because it can be
// slow to get. No diff compares foreign keys, and row counts are needed only if the
// diff compares them. Every differ passes this for a table, even if it doesn't use
// the count itself, so that they share one entry in the metadata cache, and a diff
// that compares the counts gets each one only once.
func (cfg *Config) metadataOpts() driver.MetadataOpts {
	return driver.MetadataOpts{SkipRowCounts: !cfg.Modes.RowCount, SkipForeignKeys: true}
}

// Modes determines what diff modes to execute.
type Modes struct {
	// Overview compares a summary of the sources.
	Overview bool

	// DBProperties compares DB properties.
	DBProperties bool

	// Schema compares table/schema structure.
	Schema bool

	// RowCount compares the row count of each table. If Schema is also true,
	// the counts are part of the schema diff, and an unknown count is left out.
	// Otherwise, the counts have their own diff, and an unknown count is an
	// error, returned after everything else is compared.
	RowCount bool

	// Data compares each row in a table. Caution: this can be slow.
	Data bool
}

// getBufferFactor returns a diffdoc.Opt for use with [diffdoc.NewUnifiedDoc]
// or [diffdoc.NewHunkDoc] that configures the [diffdoc.Doc] to use buffers
// created by cfg.Run.Files. These buffers spill over to disk after a size
// threshold, which is helpful when diffing large files.
func getBufFactory(cfg *Config) diffdoc.Opt {
	if cfg == nil || cfg.Run == nil || cfg.Run.Files == nil {
		return diffdoc.OptBufferFactory(ioz.NewDefaultBuffer)
	}

	return diffdoc.OptBufferFactory(cfg.Run.Files.NewBuffer)
}
