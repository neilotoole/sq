package sqlite3_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/testh"
)

// TestMetadata_UnreadableVTab verifies that a virtual table that can't be
// opened is reported with an error, and doesn't prevent sq from reading the
// metadata of the other tables.
// See: https://github.com/neilotoole/sq/issues/1693
func TestMetadata_UnreadableVTab(t *testing.T) {
	th := testh.New(t)
	src := th.Add(testh.UnreadableVTabSource(t, "@vtab"))

	srcMeta, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.Equal(t, []string{"no_module", "no_tokenizer", "plain"}, srcMeta.TableNames())
	require.Equal(t, int64(3), srcMeta.TableCount)

	plain := srcMeta.Table("plain")
	require.Equal(t, int64(2), plain.RowCount)
	require.Len(t, plain.Columns, 1)
	require.Empty(t, plain.Error)
	require.Empty(t, plain.Definition)

	testCases := []struct {
		tbl, wantErr, wantDDL string
		otherCase             string
	}{
		{"no_module", testh.VTabNoModuleErr, testh.VTabNoModuleDDL, "NO_Module"},
		{"no_tokenizer", testh.VTabNoTokenizerErr, testh.VTabNoTokenizerDDL, "NO_Tokenizer"},
	}
	for _, tc := range testCases {
		t.Run(tc.tbl, func(t *testing.T) {
			got := srcMeta.Table(tc.tbl)
			require.Equal(t, tc.wantErr, got.Error)
			require.Equal(t, tc.wantDDL, got.Definition)
			require.Equal(t, "main."+tc.tbl, got.FQName)
			require.Equal(t, sqlz.TableTypeVirtual, got.TableType)
			require.Equal(t, sqlz.TableTypeTable, got.DBTableType)
			require.Equal(t, int64(-1), got.RowCount, "row count is unknown")
			require.Empty(t, got.Columns)

			// Inspecting the table by name gives the same result, in any case.
			for _, name := range []string{tc.tbl, tc.otherCase} {
				tblMeta, err := th.TableMetadata(src, name)
				require.NoError(t, err)
				require.Equal(t, got, tblMeta)
			}
		})
	}
}

// TestMetadata_UnreadableVTab_Only tests a source that has no readable tables.
func TestMetadata_UnreadableVTab_Only(t *testing.T) {
	th := testh.New(t)
	src := th.Add(testh.UnreadableVTabSource(t, "@vtab"))
	th.ExecSQL(src, "DROP TABLE plain")

	srcMeta, err := th.SourceMetadata(src)
	require.NoError(t, err)
	require.Equal(t, []string{"no_module", "no_tokenizer"}, srcMeta.TableNames())
}

// TestMetadata_UnreadableVTab_Canceled verifies that a canceled context is
// returned as an error, and isn't reported as an unreadable table.
func TestMetadata_UnreadableVTab_Canceled(t *testing.T) {
	th := testh.New(t)
	src := th.Add(testh.UnreadableVTabSource(t, "@vtab"))
	grip := th.Open(src)

	ctx, cancel := context.WithCancel(th.Context)
	cancel()

	_, err := grip.SourceMetadata(ctx, false)
	require.ErrorIs(t, err, context.Canceled)
	_, err = grip.TableMetadata(ctx, "no_module")
	require.ErrorIs(t, err, context.Canceled)
}
