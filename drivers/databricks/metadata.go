package databricks

import (
	"context"
	"database/sql"

	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// getSourceMetadata returns metadata for src.
func getSourceMetadata(_ context.Context, _ *source.Source, _ *sql.DB, _ bool) (*metadata.Source, error) {
	return nil, errUnsupported("source metadata")
}

// getTableMetadata returns metadata for the table tblName.
func getTableMetadata(_ context.Context, _ *sql.DB, _ string) (*metadata.Table, error) {
	return nil, errUnsupported("table metadata")
}
