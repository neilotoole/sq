package databricks

import (
	"context"
	"database/sql"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/sqlz"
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

// getDBSemver returns the Databricks SQL version as a semver, such as
// "v2026.48.0" for dbsql_version "2026.48".
func getDBSemver(ctx context.Context, db sqlz.DB) (string, error) {
	ver, err := queryString(ctx, db, `SELECT current_version().dbsql_version`)
	if err != nil {
		return "", err
	}
	if ver == "" {
		return "", errz.New("databricks: empty dbsql_version")
	}
	if strings.Count(ver, ".") < 2 {
		ver += ".0"
	}
	return "v" + ver, nil
}
