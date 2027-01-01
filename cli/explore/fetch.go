package explore

import (
	"context"
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// metaFetcher is the minimum metadata surface the explore TUI needs.
// Implemented by a real adapter over *run.Run and by test fakes.
type metaFetcher interface {
	Reset() error
	FetchSourceOverview(ctx context.Context, handle string) (*metadata.Source, error)
	FetchTableNames(ctx context.Context, handle string) ([]string, error)
	FetchTableMeta(ctx context.Context, handle, tableName string) (*metadata.Table, error)
}

func fetchSourceOverviewCmd(ctx context.Context, f metaFetcher, handle string) tea.Cmd {
	return func() tea.Msg {
		meta, err := f.FetchSourceOverview(ctx, handle)
		return sourceOverviewLoadedMsg{handle: handle, meta: meta, err: err}
	}
}

// fetchTableNamesCmd returns a tea.Cmd that fetches table names and
// dispatches a tableNamesLoadedMsg.
func fetchTableNamesCmd(ctx context.Context, f metaFetcher, handle string) tea.Cmd {
	return func() tea.Msg {
		names, err := f.FetchTableNames(ctx, handle)
		return tableNamesLoadedMsg{handle: handle, names: names, err: err}
	}
}

// fetchTableMetaCmd returns a tea.Cmd that fetches per-table metadata
// and dispatches a tableMetaLoadedMsg.
func fetchTableMetaCmd(ctx context.Context, f metaFetcher, handle, tableName string) tea.Cmd {
	return func() tea.Msg {
		meta, err := f.FetchTableMeta(ctx, handle, tableName)
		return tableMetaLoadedMsg{handle: handle, tableName: tableName, meta: meta, err: err}
	}
}

// runFetcher adapts *run.Run to the metaFetcher interface.
type runFetcher struct {
	ru *run.Run
}

func newRunFetcher(ru *run.Run) *runFetcher { return &runFetcher{ru: ru} }

// Reset releases open databases so document drivers recheck the file
// when the new metadata requests open the source.
func (rf *runFetcher) Reset() error { return rf.ru.Grips.Reset() }

// Keep metadata in the current schema tree only. Reloading replaces the
// tree and reads fresh names without scanning every table in the source.
func (rf *runFetcher) open(ctx context.Context, handle string) (driver.Grip, error) {
	src, err := rf.ru.Config.Collection.Get(handle)
	if err != nil {
		return nil, err
	}
	return rf.ru.Grips.Open(ctx, src, driver.ModeReadOnly)
}

func (rf *runFetcher) FetchSourceOverview(ctx context.Context, handle string) (*metadata.Source, error) {
	grip, err := rf.open(ctx, handle)
	if err != nil {
		return nil, err
	}
	return grip.SourceMetadata(ctx, true, driver.MetadataOpts{SkipRowCounts: true})
}

func (rf *runFetcher) FetchTableNames(ctx context.Context, handle string) ([]string, error) {
	grip, err := rf.open(ctx, handle)
	if err != nil {
		return nil, err
	}
	db, err := grip.DB(ctx)
	if err != nil {
		return nil, err
	}
	return grip.SQLDriver().ListTableNames(ctx, db, grip.Source().Schema, true, true)
}

func (rf *runFetcher) FetchTableMeta(ctx context.Context, handle, tableName string) (*metadata.Table, error) {
	grip, err := rf.open(ctx, handle)
	if err != nil {
		return nil, err
	}
	return grip.TableMetadata(ctx, tableName, driver.MetadataOpts{})
}

// previewFunc is the signature used to launch a preview-row stream.
// Kept as a function value so tests can substitute a stub.
type previewFunc func(ctx context.Context, send func(any), handle, table string, n int)

// runPreview is the production implementation of previewFunc. It
// constructs a previewWriter (which streams up to n records via send)
// and executes the SLQ query in a Bubble Tea command. Errors are reported back
// to the caller via send(previewErrMsg{...}).
func (rf *runFetcher) runPreview(ctx context.Context, send func(any), handle, table string, n int) {
	// The writer stops the pipeline once it has enough rows by canceling
	// this context with cause errz.ErrStop, rather than invoking the
	// cancelFn that ExecSLQ passes to Open, because the RecordWriter contract
	// reserves that cancelFn for Wait.
	ctx, stop := context.WithCancelCause(ctx)
	pw := newPreviewWriter(handle, table, n, send, func() { stop(errz.ErrStop) })
	qc := &libsq.QueryContext{
		Collection: rf.ru.Config.Collection,
		Grips:      rf.ru.Grips,
		AccessMode: driver.ModeReadOnly,
	}
	// SLQ row-limit: `@handle.table | .[0:N]`.
	query := fmt.Sprintf("%s.%s | .[0:%d]", handle, stringz.EncodeStringLiteral(table), n)
	defer stop(nil)
	err := libsq.ExecSLQ(ctx, qc, query, pw)
	// The producer also closes the channel on a scan error. Only label a
	// preview complete once the query and writer have both finished.
	_, waitErr := pw.Wait()
	if err == nil {
		err = waitErr
	}
	capped := errors.Is(context.Cause(ctx), errz.ErrStop)
	if err == nil || errors.Is(err, errz.ErrStop) || capped && errors.Is(err, context.Canceled) {
		send(previewRowsAppendedMsg{handle: handle, tableName: table, done: true})
		return
	}
	// Closing a preview cancels the parent context.
	if !errors.Is(err, context.Canceled) {
		lg.FromContext(ctx).Error("explore: preview query failed",
			lga.Src, handle, lga.Table, table, lga.Err, err)
		send(previewErrMsg{handle: handle, tableName: table, err: err})
	}
}
