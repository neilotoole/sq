package rqlite

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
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

	stmt := buildCreateTableStmt(tablefq.New("t"), &schema.Table{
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

// TestAlterColTypeEdits_Collate verifies the COLLATE handling of
// alterColTypeEdits: a column changed to UUID gets the single clause
// COLLATE NOCASE, and a UUID column changed to another kind loses only its
// COLLATE NOCASE. Mirrors the sqlite3 driver test.
func TestAlterColTypeEdits_Collate(t *testing.T) {
	testCases := []struct {
		name string
		col  string
		knd  kind.Kind
		want string
	}{
		{
			name: "uuid_to_text_drops_nocase",
			col:  `"u" UUID TEXT COLLATE NOCASE NOT NULL`,
			knd:  kind.Text,
			want: `"u" TEXT NOT NULL`,
		},
		{
			name: "declared_uuid_to_text_drops_nocase",
			col:  `"u" UUID collate nocase`,
			knd:  kind.Text,
			want: `"u" TEXT`,
		},
		{
			name: "uuid_to_text_keeps_other_collate",
			col:  `"u" UUID TEXT COLLATE RTRIM COLLATE NOCASE`,
			knd:  kind.Text,
			want: `"u" TEXT COLLATE RTRIM`,
		},
		{
			name: "non_uuid_keeps_nocase",
			col:  `"w" TEXT COLLATE NOCASE NOT NULL`,
			knd:  kind.Int,
			want: `"w" INTEGER COLLATE NOCASE NOT NULL`,
		},
		{
			name: "text_to_uuid_replaces_collate",
			col:  `"w" TEXT COLLATE BINARY`,
			knd:  kind.UUID,
			want: `"w" UUID TEXT COLLATE NOCASE`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ddl := "CREATE TABLE t (" + tc.col + ")"
			colDefs, err := sqlparser.ExtractCreateTableStmtColDefs(ddl)
			require.NoError(t, err)
			require.Len(t, colDefs, 1)

			got, err := sqlparser.ApplyEdits(ddl, alterColTypeEdits(context.Background(), ddl, colDefs[0], tc.knd))
			require.NoError(t, err)
			require.Equal(t, "CREATE TABLE t ("+tc.want+")", got)
		})
	}
}
