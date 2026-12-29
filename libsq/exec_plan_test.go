package libsq_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3"
	"github.com/neilotoole/sq/libsq"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// TestQueryPlan_scratch verifies that planning a query doesn't create the
// scratch database that the query executes on, and that the scratch database is
// closed before the query's sources, which were opened first. A scratch database
// that attaches a source's file needs both.
func TestQueryPlan_scratch(t *testing.T) {
	const join = sakila.Duck + ".actor | join(" + sakila.SL3 + ".film_actor, .actor_id) | .first_name | .[0:2]"

	testCases := []struct {
		name     string
		query    string
		srcs     []string
		wantRecs int
	}{
		{name: "join", query: join, srcs: []string{sakila.Duck, sakila.SL3}, wantRecs: 2},
		{name: "no_table", query: "1+2", wantRecs: 1},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			th := testh.New(t, testh.OptReadOnly())
			coll := th.NewCollection(tc.srcs...)

			var (
				fpath  string
				srcDBs []*sql.DB
				// closed is the number of scratch databases that were closed.
				closed int
			)
			newGrips := func() *driver.Grips {
				grips := driver.NewGrips(th.Registry(), th.Files(), nil, driver.ScratchEngines{Join: testh.ScratchEngine{
					ScratchEngine: sqlite3.ScratchEngine{},
					NewSourceFn: func(ctx context.Context, name string) (*source.Source, func() error, error) {
						fpath = name
						src, clnup, err := sqlite3.ScratchEngine{}.NewSource(ctx, name)
						return src, func() error {
							closed++
							for _, db := range srcDBs {
								require.NoError(t, db.PingContext(ctx), "a source was closed before the scratch db")
							}
							return clnup()
						}, err
					},
				}})
				t.Cleanup(func() { _ = grips.Close() })
				return grips
			}

			grips := newGrips()
			qc := &libsq.QueryContext{Collection: coll, Grips: grips, AccessMode: driver.ModeReadOnly}
			res, err := libsq.SLQ2SQL(th.Context, qc, tc.query)
			require.NoError(t, err)
			require.NotEmpty(t, res.SQL)
			require.NotEmpty(t, fpath)
			require.NoDirExists(t, filepath.Dir(fpath), "rendering must not create a scratch db")
			require.NoError(t, grips.Close())
			require.Zero(t, closed)

			// Execute with new grips. The ones above already have the sources open, which
			// would hide a scratch database that's opened too early.
			grips = newGrips()
			qc.Grips = grips
			sink, err := th.QuerySLQWithContext(tc.query, qc)
			require.NoError(t, err)
			require.Len(t, sink.Recs, tc.wantRecs)
			require.True(t, ioz.FileAccessible(fpath))

			for _, src := range coll.Sources() {
				// This returns the grip that the query used. Opening it again mustn't make
				// it close before the scratch db.
				grip, err := grips.Open(th.Context, src, qc.AccessMode)
				require.NoError(t, err)
				db, err := grip.DB(th.Context)
				require.NoError(t, err)
				srcDBs = append(srcDBs, db)
			}
			require.NoError(t, grips.Close())
			require.Equal(t, 1, closed)
			_, err = os.Stat(filepath.Dir(fpath))
			require.ErrorIs(t, err, os.ErrNotExist)
		})
	}
}
