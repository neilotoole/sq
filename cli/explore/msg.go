// Package explore implements the `sq explore` TUI metadata explorer.
package explore

import (
	"context"

	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// A reply belongs to a particular load of a source, table or row preview.
// The user may have moved away and back by the time it arrives.
type sourceReply struct {
	ctx context.Context
	msg any
}

type previewReply struct {
	buf *previewBuffer
	msg any
}

// sourceOverviewLoadedMsg is dispatched when a source's overview
// metadata (noSchema=true) returns. err is non-nil if the load failed;
// the UI surfaces the error inline rather than exiting.
type sourceOverviewLoadedMsg struct {
	meta   *metadata.Source
	err    error
	handle string
}

// tableNamesLoadedMsg is dispatched when ListTableNames returns
// for handle.
type tableNamesLoadedMsg struct {
	err    error
	handle string
	names  []string
}

// tableMetaLoadedMsg is dispatched when TableMetadata returns
// for handle.tableName.
type tableMetaLoadedMsg struct {
	meta      *metadata.Table
	err       error
	handle    string
	tableName string
}

// previewMetaLoadedMsg is dispatched by the preview RecordWriter
// when the record-stream's header (column meta) arrives.
type previewMetaLoadedMsg struct {
	handle    string
	tableName string
	recMeta   record.Meta
}

// previewRowsAppendedMsg carries a batch of preview rows from the
// custom RecordWriter to the detail pane.
type previewRowsAppendedMsg struct {
	handle    string
	tableName string
	rows      []record.Record
	done      bool // true when the upstream stream has finished
}

// previewErrMsg is dispatched when the preview pipeline errors.
type previewErrMsg struct {
	err       error
	handle    string
	tableName string
}
