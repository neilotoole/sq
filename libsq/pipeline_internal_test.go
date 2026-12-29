package libsq

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/ast/render"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/driver/dialect"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

type versionProbeGrip struct {
	driver.Grip
	calls int
}

func (g *versionProbeGrip) DBSemver(context.Context) (string, error) {
	g.calls++
	return "", errz.New("version unavailable")
}

func TestPipeline_tableDBSemver(t *testing.T) {
	grip := &versionProbeGrip{}
	p := &pipeline{}
	// Planning and rendering must share the failed lookup. The next
	// query can retry it before reserving a connection.
	require.Empty(t, p.tableDBSemver(t.Context(), grip))
	require.Empty(t, p.tableDBSemver(t.Context(), grip))
	require.Equal(t, 1, grip.calls)
	next := &pipeline{}
	require.Empty(t, next.tableDBSemver(t.Context(), grip))
	require.Equal(t, 2, grip.calls)
}

// recordPeak increments active, advances peak to the running maximum, and
// returns the new active count. The caller must decrement active when its
// task finishes.
func recordPeak(active, peak *atomic.Int32) int32 {
	n := active.Add(1)
	for {
		p := peak.Load()
		if n <= p || peak.CompareAndSwap(p, n) {
			return n
		}
	}
}

// TestRunConcurrently verifies that runConcurrently, which copies tables to a
// multi-writer scratch DB, runs funcs concurrently. Each func blocks until a
// second one is simultaneously in-flight, so the overlap is observed
// deterministically rather than depending on sleep timing (which could flake
// on a loaded runner).
func TestRunConcurrently(t *testing.T) {
	const n = 4
	var (
		active, peak atomic.Int32
		once         sync.Once
		twoInFlight  = make(chan struct{})
	)

	fns := make([]func(context.Context) error, n)
	for i := range fns {
		fns[i] = func(context.Context) error {
			cur := recordPeak(&active, &peak)
			defer active.Add(-1)
			if cur >= 2 {
				once.Do(func() { close(twoInFlight) })
			}
			// Block until two funcs are concurrently in-flight. The timeout is
			// a safety valve: it fires only if runConcurrently failed to run them
			// concurrently, so the assertion below fails cleanly instead of the
			// test hanging.
			select {
			case <-twoInFlight:
			case <-time.After(3 * time.Second):
			}
			return nil
		}
	}

	require.NoError(t, runConcurrently(t.Context(), fns))
	require.Greater(t, peak.Load(), int32(1))
}

var errCopyStub = errors.New("stub read")

type copyStubDriver struct {
	driver.SQLDriver
	singleWriter bool
}

func (d *copyStubDriver) ErrWrapFunc() func(error) error {
	return func(err error) error { return err }
}

func (d *copyStubDriver) Dialect() dialect.Dialect {
	return dialect.Dialect{SingleWriter: d.singleWriter}
}

// copyStubGrip is a grip whose reads all fail, once two of them are in flight or
// wait has passed. It can also be the scratch database that they're copied to.
type copyStubGrip struct {
	driver.Grip
	src          *source.Source
	drvr         copyStubDriver
	twoInFlight  chan struct{}
	wait         time.Duration
	active, peak atomic.Int32
}

func (g *copyStubGrip) Source() *source.Source      { return g.src }
func (g *copyStubGrip) SQLDriver() driver.SQLDriver { return &g.drvr }

func (g *copyStubGrip) DB(context.Context) (*sql.DB, error) {
	defer g.active.Add(-1)
	if recordPeak(&g.active, &g.peak) == 2 {
		close(g.twoInFlight)
	}
	select {
	case <-g.twoInFlight:
	case <-time.After(g.wait):
	}
	return nil, errCopyStub
}

// TestCopyReads_singleWriter verifies that copyReads doesn't write to a
// single-writer scratch DB concurrently, which fails with "database is locked"
// (gh975), and that it does for a multi-writer one. Both reads are of the same
// source. The fan-in, for a single writer, reads a source's tables one at a time,
// but the concurrent path overlaps them.
func TestCopyReads_singleWriter(t *testing.T) {
	testCases := []struct {
		name         string
		wait         time.Duration
		singleWriter bool
		wantPeak     int32
	}{
		// The first read waits this long for a second one that must not start.
		{name: "single", singleWriter: true, wait: 200 * time.Millisecond, wantPeak: 1},
		// The reads don't wait, unless the second one fails to start.
		{name: "multi", singleWriter: false, wait: 10 * time.Second, wantPeak: 2},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			from := &copyStubGrip{
				src:         &source.Source{Handle: "@from"},
				twoInFlight: make(chan struct{}),
				wait:        tc.wait,
			}
			to := &copyStubGrip{
				src:  &source.Source{Handle: "@join"},
				drvr: copyStubDriver{singleWriter: tc.singleWriter},
			}
			reads := make([]*plannedRead, 2)
			for i := range reads {
				tbl := tablefq.New(fmt.Sprintf("tbl%d", i))
				reads[i] = &plannedRead{fromGrip: from, plan: &driver.TableReadPlan{}, fromTbl: tbl, toTbl: tbl}
			}

			require.ErrorIs(t, copyReads(t.Context(), to, copyStubEngine{}, reads), errCopyStub)
			require.Equal(t, tc.wantPeak, from.peak.Load())
		})
	}
}

// copyStubEngine is a ScratchEngine whose column of kind.Unknown holds nothing.
type copyStubEngine struct{ driver.ScratchEngine }

func (copyStubEngine) ChecksCopies() bool { return false }

func (copyStubEngine) Holds(knd kind.Kind, _ any) bool { return knd != kind.Unknown }

// TestScratchCheck_kinds checks that scratchCheck uses the kinds that the
// scratch table is created with, although reading a record can change them.
func TestScratchCheck_kinds(t *testing.T) {
	grip := &copyStubGrip{src: &source.Source{Handle: "@from"}}
	recMeta := record.Meta{record.NewFieldMeta(&record.ColumnTypeData{Name: "v", Kind: kind.Unknown}, "v")}
	check := scratchCheck(grip, grip, copyStubEngine{})(recMeta)

	record.SetKindIfUnknown(recMeta, 0, kind.Datetime)
	require.ErrorContains(t, check(record.Record{time.Now()}), "@from: column {v}")
}

// TestPipeline_nameTable checks that a table keeps the name that it's given.
func TestPipeline_nameTable(t *testing.T) {
	a, err := ast.Parse(lg.Discard(), "@sakila.actor")
	require.NoError(t, err)
	tbl := ast.FindNodes[*ast.TblSelectorNode](a)[0]

	p := newPipeline(&QueryContext{})
	name := tablefq.T{Schema: "alt", Table: "actor"}
	require.NoError(t, p.nameTable(tbl, name))
	require.NoError(t, p.nameTable(tbl, name))
	err = p.nameTable(tbl, tablefq.New("actor"))
	require.EqualError(t, err, `table {.actor} is already named "alt"."actor" in SQL: can't name it "actor"`)
	require.Equal(t, name, p.tableNames[tbl])
}

// TestPipeline_clauseRefs_unresolvedGroupKey checks a group_by name that could
// be a table's column or a result column. If the database would take it to be
// the result column, it must not be left to the database. No query gets that
// far, because resolveTakenNames asks first, so the test leaves that out.
func TestPipeline_clauseRefs_unresolvedGroupKey(t *testing.T) {
	a, err := ast.Parse(lg.Discard(), "@sakila.payment | .staff_id:amount, count:n | group_by(.amount)")
	require.NoError(t, err)
	coll := &source.Collection{}
	require.NoError(t, coll.Add(&source.Source{Handle: "@sakila", Location: location.Parse(drivertype.None, "x")}))
	p := &pipeline{qc: &QueryContext{Collection: coll}, rc: &render.Context{}}
	qm, err := buildSingleQueryModel(p.qc, a, nil)
	require.NoError(t, err)

	_, err = p.clauseRefs(qm, false, clauseGroupBy)
	require.NoError(t, err, "another database takes the name to be the table's column")

	qm.resultColsFirst = true
	_, err = p.clauseRefs(qm, false, clauseGroupBy)
	require.EqualError(t, err, "invalid query: can't tell whether {.amount} is a column or a result column")
}
