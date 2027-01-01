package driver_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestGrip_SkipForeignKeys verifies that on every driver, metadata that's read with
// SkipForeignKeys has no foreign keys, and is otherwise the same as without it.
func TestGrip_SkipForeignKeys(t *testing.T) {
	t.Parallel()

	handles := append(sakila.SQLAll(), sakila.XLSX, sakila.CSVActor)
	for _, handle := range handles {
		t.Run(handle, func(t *testing.T) {
			t.Parallel()

			th := testh.New(t)
			grip := th.Open(th.Source(handle))

			// The film table has both outgoing and incoming foreign keys.
			tbls, hasFKs := []string{sakila.TblFilm, sakila.ViewFilmList}, true
			switch handle {
			case sakila.CSVActor:
				tbls, hasFKs = []string{source.MonotableName}, false
			case sakila.XLSX, sakila.Cass:
				// These have no views.
				tbls, hasFKs = tbls[:1], false
			case sakila.CH:
				hasFKs = false
			}

			requireSameExceptFKs := func(want, got *metadata.Table) {
				t.Helper()
				require.NotNil(t, got)
				require.NotEmpty(t, got.Columns)
				require.Nil(t, got.FK, got.Name)
				want = want.Clone()
				want.FK = nil
				require.Equal(t, want, got.Clone())
			}

			var names []string // As the database spells them.
			for i, tbl := range tbls {
				want, err := grip.TableMetadata(th.Context, tbl, driver.MetadataOpts{})
				require.NoError(t, err)
				require.Equal(t, hasFKs && i == 0, want.FK != nil)
				got, err := grip.TableMetadata(th.Context, tbl, driver.MetadataOpts{SkipForeignKeys: true})
				require.NoError(t, err)
				requireSameExceptFKs(want, got)
				names = append(names, got.Name)
			}

			want, err := grip.SourceMetadata(th.Context, false, driver.MetadataOpts{})
			require.NoError(t, err)
			require.Equal(t, hasFKs, want.Table(names[0]).FK != nil)
			got, err := grip.SourceMetadata(th.Context, false, driver.MetadataOpts{SkipForeignKeys: true})
			require.NoError(t, err)
			for _, tbl := range got.Tables {
				require.Nil(t, tbl.FK, tbl.Name)
			}

			// Other tests can create tables in the database at the same time, so
			// compare only the tables that they don't change.
			for _, name := range names {
				requireSameExceptFKs(want.Table(name), got.Table(name))
			}
		})
	}
}
