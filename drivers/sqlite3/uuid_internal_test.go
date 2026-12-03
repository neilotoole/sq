package sqlite3

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
)

// execRecorder is a sqlz.DB that records the last statement passed
// to ExecContext.
type execRecorder struct {
	sqlz.DB
	query string
}

func (r *execRecorder) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	r.query = query
	return nil, nil //nolint:nilnil // The result is unused.
}

func TestKindUUID_CreateTable(t *testing.T) {
	require.Equal(t, "UUID TEXT", DBTypeForKind(kind.UUID))

	stmt := buildCreateTableStmt(&schema.Table{
		Name: "t",
		Cols: []*schema.Column{{Name: "id", Kind: kind.UUID, NotNull: true, HasDefault: true}},
	})
	require.Contains(t, stmt, `"id" UUID TEXT COLLATE NOCASE DEFAULT '00000000-0000-0000-0000-000000000000' NOT NULL`)
}

func TestKindUUID_AlterTableAddColumn(t *testing.T) {
	rec := &execRecorder{}
	d := &driveri{}
	require.NoError(t, d.AlterTableAddColumn(context.Background(), rec, "t", "id", kind.UUID))
	require.Contains(t, rec.query, "UUID TEXT COLLATE NOCASE")
}
