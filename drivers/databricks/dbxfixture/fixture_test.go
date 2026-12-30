package dbxfixture

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

// fakeBackend is an in-memory backend for fixture tests.
type fakeBackend struct {
	catalogs map[string]*catalogInfo

	// execHook, if set, runs for each submitted statement; a non-nil error
	// fails the statement.
	execHook func(ctx context.Context, stmt string) error
	// failHook, if set, runs like execHook but also gets the statement's
	// fail hook, as the real client calls it on a poll failure.
	failHook func(ctx context.Context, stmt string, onFail func()) error

	// countOverride, if set, replaces a table's count in the verify query.
	countOverride map[string]string

	// onGet, if set, runs at the start of each getCatalog, with the read
	// count.
	onGet func(name string, n int)

	// onCreate, if set, runs at the start of createCatalog.
	onCreate func(name string)

	// listErr, if set, is returned by listCatalogs.
	listErr error

	setCommentErr error
	createdAt     time.Time

	// setCommentNoApply makes setComment fail without applying the comment.
	setCommentNoApply bool

	// ignoreCtx makes exec submit even when its ctx is done, unlike the real
	// client, so that tests see the fixture's own scheduling checks.
	ignoreCtx bool

	// existsButHidden makes createCatalog report that the catalog exists
	// while getCatalog keeps reporting it missing.
	existsButHidden bool

	tableInflight map[string]int
	calls         []string
	gets          int
	maxPerTable   int
	submits       atomic.Int32
	mu            sync.Mutex
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		catalogs:      map[string]*catalogInfo{},
		tableInflight: map[string]int{},
		createdAt:     time.Unix(1796800000, 0).UTC(),
	}
}

func (b *fakeBackend) record(call string) {
	b.mu.Lock()
	b.calls = append(b.calls, call)
	b.mu.Unlock()
}

func (b *fakeBackend) callLog() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.calls...)
}

// mutations returns the recorded calls that change state.
func (b *fakeBackend) mutations() []string {
	var muts []string
	for _, c := range b.callLog() {
		if !strings.HasPrefix(c, "get ") && !strings.HasPrefix(c, "list") {
			muts = append(muts, c)
		}
	}
	return muts
}

func (b *fakeBackend) getCatalog(_ context.Context, name string) (*catalogInfo, error) {
	b.record("get " + name)
	b.mu.Lock()
	b.gets++
	n := b.gets
	b.mu.Unlock()
	if b.onGet != nil {
		b.onGet(name, n)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if info := b.catalogs[name]; info != nil {
		c := *info
		return &c, nil
	}
	return nil, nil //nolint:nilnil // Missing is not an error, as in the client.
}

func (b *fakeBackend) listCatalogs(context.Context) ([]catalogInfo, error) {
	b.record("list")
	if b.listErr != nil {
		return nil, b.listErr
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var infos []catalogInfo
	for _, info := range b.catalogs {
		infos = append(infos, *info)
	}
	return infos, nil
}

func (b *fakeBackend) createCatalog(_ context.Context, name, comment string) error {
	b.record("create " + name)
	if b.onCreate != nil {
		b.onCreate(name)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.catalogs[name]; ok || b.existsButHidden {
		return errCatalogExists
	}
	b.catalogs[name] = &catalogInfo{Name: name, Comment: comment, CreatedAt: b.createdAt}
	return nil
}

func (b *fakeBackend) setComment(_ context.Context, name, comment string) error {
	b.record("comment " + name + " " + comment)
	b.mu.Lock()
	defer b.mu.Unlock()
	if info, ok := b.catalogs[name]; ok && !b.setCommentNoApply {
		info.Comment = comment
	}
	return b.setCommentErr
}

func (b *fakeBackend) deleteCatalog(_ context.Context, name string) error {
	b.record("delete " + name)
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.catalogs, name)
	return nil
}

func (b *fakeBackend) exec(ctx context.Context, _, _, stmt string, onFail func()) ([][]*string, error) {
	if err := ctx.Err(); err != nil && !b.ignoreCtx {
		return nil, err // As the real client: nothing is submitted.
	}
	b.submits.Add(1)
	b.record("exec " + firstLine(stmt))

	if m := alterTableRe.FindStringSubmatch(stmt); m != nil {
		b.mu.Lock()
		b.tableInflight[m[1]]++
		b.maxPerTable = max(b.maxPerTable, b.tableInflight[m[1]])
		b.mu.Unlock()
		defer func() {
			b.mu.Lock()
			b.tableInflight[m[1]]--
			b.mu.Unlock()
		}()
		time.Sleep(time.Millisecond)
	}

	if b.execHook != nil {
		if err := b.execHook(ctx, stmt); err != nil {
			return nil, err
		}
	}
	if b.failHook != nil {
		if err := b.failHook(ctx, stmt, onFail); err != nil {
			return nil, err
		}
	}

	if strings.HasPrefix(stmt, "SELECT '") && strings.Contains(stmt, "count(*)") {
		return b.countRows(stmt), nil
	}
	return nil, nil
}

// countRows answers the verify query with the data file's row counts.
func (b *fakeBackend) countRows(stmt string) [][]*string {
	st, _ := loadStages()
	var rows [][]*string
	for part := range strings.SplitSeq(stmt, " UNION ALL ") {
		tbl := strings.TrimPrefix(part, "SELECT '")
		tbl = tbl[:strings.IndexByte(tbl, '\'')]
		n := strconv.Itoa(st.expectedRows[tbl])
		if v, ok := b.countOverride[tbl]; ok {
			n = v
		}
		rows = append(rows, []*string{&tbl, &n})
	}
	return rows
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// newTestFixture returns a fixture using be, pinned to testCatalog, with
// short timings.
func newTestFixture(t *testing.T, be backend) *Fixture {
	t.Helper()
	cfg, err := ParseLocation(testLoc + "?catalog=" + testCatalog)
	require.NoError(t, err)
	f, err := newFixture(cfg, be)
	require.NoError(t, err)
	f.lockDir = tu.TempDir(t)
	f.lockTimeout = 2 * time.Second
	f.pollEvery = 10 * time.Millisecond
	f.log = slog.New(slog.DiscardHandler)
	return f
}

const testCatalog = "sq_test_dev_unit"

func TestEnsureBuilds(t *testing.T) {
	be := newFakeBackend()
	f := newTestFixture(t, be)

	catalog, schema, err := f.Ensure(context.Background())
	require.NoError(t, err)
	require.Equal(t, testCatalog, catalog)
	require.Equal(t, Schema, schema)
	require.Equal(t, completeComment(f.hash), be.catalogs[testCatalog].Comment)

	// Stages run in order: schema, tables, data, constraints, views, verify,
	// then the complete marker.
	stage := func(call string) int {
		switch {
		case strings.HasPrefix(call, "create "):
			return 0
		case strings.HasPrefix(call, "exec CREATE SCHEMA"):
			return 1
		case strings.HasPrefix(call, "exec CREATE TABLE"):
			return 2
		case strings.HasPrefix(call, "exec INSERT"):
			return 3
		case strings.HasPrefix(call, "exec ALTER TABLE"):
			return 4
		case strings.HasPrefix(call, "exec CREATE VIEW"):
			return 5
		case strings.HasPrefix(call, "exec SELECT"):
			return 6
		case strings.HasPrefix(call, "comment "):
			return 7
		}
		return -1
	}
	last := -1
	counts := map[int]int{}
	for _, call := range be.mutations() {
		s := stage(call)
		require.GreaterOrEqual(t, s, last, "out of order: %s", call)
		last = s
		counts[s]++
	}
	require.Equal(t, map[int]int{0: 1, 1: 1, 2: 16, 3: 23, 4: 24, 5: 7, 6: 1, 7: 1}, counts)
	require.Equal(t, 1, be.maxPerTable, "one table's constraints must run one at a time")
}

func TestEnsureCompleteSameHash(t *testing.T) {
	be := newFakeBackend()
	f := newTestFixture(t, be)
	be.catalogs[testCatalog] = &catalogInfo{Name: testCatalog, Comment: completeComment(f.hash)}

	_, _, err := f.Ensure(context.Background())
	require.NoError(t, err)
	require.Empty(t, be.mutations())
}

// TestEnsureSweepWarning verifies that a failed sweep doesn't fail Ensure, and
// that the warning it logs doesn't contain the workspace's host.
func TestEnsureSweepWarning(t *testing.T) {
	t.Setenv(EnvVar, testLoc)
	be := newFakeBackend()
	f := newTestFixture(t, be)
	be.catalogs[testCatalog] = &catalogInfo{Name: testCatalog, Comment: completeComment(f.hash)}
	be.listErr = errors.New(`Get "https://` + f.cfg.Host + `/api": lookup ` + f.cfg.Host + ": no such host")
	var buf bytes.Buffer
	f.log = slog.New(slog.NewTextHandler(&buf, nil))

	_, _, err := f.Ensure(context.Background())
	require.NoError(t, err)
	require.Contains(t, buf.String(), "Sweep fixture run catalogs")
	require.Contains(t, buf.String(), "no such host")
	require.NotContains(t, buf.String(), f.cfg.Host)
}

func TestEnsureRefuses(t *testing.T) {
	old := time.Now().Add(-11 * time.Minute)
	testCases := []struct {
		name    string
		comment string
		wantErr string
	}{
		{"other_hash", completeComment("00000000"), "different Sakila SQL"},
		{"not_ours", "made by hand", "not a fixture catalog"},
		{"no_comment", "", "not a fixture catalog"},
		{"abandoned", buildingComment(old), "abandoned build"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			be := newFakeBackend()
			f := newTestFixture(t, be)
			be.catalogs[testCatalog] = &catalogInfo{Name: testCatalog, Comment: tc.comment}

			_, _, err := f.Ensure(context.Background())
			require.ErrorContains(t, err, tc.wantErr)
			require.Empty(t, be.mutations())
			if tc.name == "other_hash" {
				require.ErrorContains(t, err, "00000000")
				require.ErrorContains(t, err, f.hash)
			}
		})
	}
}

// TestEnsureSlowBuilderClock checks that Ensure judges a build abandoned by
// both its created_at and its marker, as Sweep does: a builder whose clock
// runs slow writes a marker that looks old, but the catalog is new, so the
// build is waited for, not reported as abandoned.
func TestEnsureSlowBuilderClock(t *testing.T) {
	be := newFakeBackend()
	f := newTestFixture(t, be)
	f.lockTimeout = 200 * time.Millisecond
	now := time.Now()
	be.catalogs[testCatalog] = &catalogInfo{
		Name: testCatalog, Comment: buildingComment(now.Add(-11 * time.Minute)), CreatedAt: now.Add(-time.Second),
	}

	_, _, err := f.Ensure(context.Background())
	require.ErrorContains(t, err, "still being built")
	require.NotContains(t, err.Error(), "abandoned")
	require.Empty(t, be.mutations())
}

// TestEnsureAbandonedFutureMarker checks that when a marker from a clock
// far ahead makes created_at decide that a build is abandoned, the error
// reports created_at's age, not a negative one.
func TestEnsureAbandonedFutureMarker(t *testing.T) {
	be := newFakeBackend()
	f := newTestFixture(t, be)
	now := time.Now()
	be.catalogs[testCatalog] = &catalogInfo{
		Name: testCatalog, Comment: buildingComment(now.Add(20 * time.Minute)), CreatedAt: now.Add(-11 * time.Minute),
	}

	_, _, err := f.Ensure(context.Background())
	require.ErrorContains(t, err, "abandoned build")
	require.ErrorContains(t, err, "(11m0s ago)")
	require.Empty(t, be.mutations())
}

func TestBuildAbandonedUnknownCreated(t *testing.T) {
	f := newTestFixture(t, newFakeBackend())
	now := time.Now()
	require.False(t, f.buildAbandoned(time.Time{}, now.Add(-time.Minute)))
	require.True(t, f.buildAbandoned(time.Time{}, now.Add(-11*time.Minute)))
	// With created_at unknown, a marker far in the future is no evidence of
	// abandonment.
	require.False(t, f.buildAbandoned(time.Time{}, now.Add(20*time.Minute)))
}

func TestEnsureWaitsForOtherBuilder(t *testing.T) {
	be := newFakeBackend()
	f := newTestFixture(t, be)
	be.catalogs[testCatalog] = &catalogInfo{Name: testCatalog, Comment: buildingComment(time.Now())}
	be.onGet = func(name string, n int) {
		if n == 5 {
			be.mu.Lock()
			be.catalogs[name].Comment = completeComment(f.hash)
			be.mu.Unlock()
		}
	}

	_, _, err := f.Ensure(context.Background())
	require.NoError(t, err)
	require.Empty(t, be.mutations())
}

func TestEnsureWaitGivesUp(t *testing.T) {
	be := newFakeBackend()
	f := newTestFixture(t, be)
	f.lockTimeout = 100 * time.Millisecond
	be.catalogs[testCatalog] = &catalogInfo{Name: testCatalog, Comment: buildingComment(time.Now())}

	_, _, err := f.Ensure(context.Background())
	require.ErrorContains(t, err, "still being built")
	require.Empty(t, be.mutations())
}

func TestEnsureCreateRace(t *testing.T) {
	be := newFakeBackend()
	f := newTestFixture(t, be)
	// The first read sees nothing; by the create, another process has
	// created and completed the catalog.
	be.onCreate = func(name string) {
		be.mu.Lock()
		be.catalogs[name] = &catalogInfo{Name: name, Comment: completeComment(f.hash)}
		be.mu.Unlock()
	}

	_, _, err := f.Ensure(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{"create " + testCatalog}, be.mutations())
}

func TestEnsureStatementFailure(t *testing.T) {
	be := newFakeBackend()
	be.ignoreCtx = true
	f := newTestFixture(t, be)
	var inserts atomic.Int32
	be.execHook = func(ctx context.Context, stmt string) error {
		if !strings.HasPrefix(stmt, "INSERT") {
			return nil
		}
		if inserts.Add(1) == 1 {
			return errors.New("quota exceeded")
		}
		<-ctx.Done() // The others are held until the failure cancels them.
		return errors.New("canceled by sibling failure")
	}

	_, _, err := f.Ensure(context.Background())
	require.ErrorContains(t, err, "quota exceeded")
	require.ErrorContains(t, err, fileData+" statement")
	require.LessOrEqual(t, int(inserts.Load()), f.parallelism,
		"no statement may be submitted after a failure")
	require.Equal(t, markerBuilding, parseMarker(be.catalogs[testCatalog].Comment).state)
	for _, call := range be.callLog() {
		require.NotContains(t, call, "exec ALTER", "no later stage may start")
	}
}

// TestEnsureFailureCause pins the reported cause to the statement that
// failed first, even when the siblings it stopped return their own errors
// before it does, as a statement waiting out its cleanup lets them. A
// sibling's unconfirmed cleanup is reported too.
func TestEnsureFailureCause(t *testing.T) {
	be := newFakeBackend()
	be.ignoreCtx = true
	f := newTestFixture(t, be)
	var (
		inserts     atomic.Int32
		siblingDone = make(chan struct{})
		once        sync.Once
	)
	be.failHook = func(ctx context.Context, stmt string, onFail func()) error {
		if !strings.HasPrefix(stmt, "INSERT") {
			return nil
		}
		switch inserts.Add(1) {
		case 1:
			for inserts.Load() < 3 { // Siblings are in flight.
				time.Sleep(time.Millisecond)
			}
			onFail() // As the real client on a poll failure, before its drain.
			<-siblingDone
			time.Sleep(20 * time.Millisecond) // Let the sibling's error land first.
			return errors.New("quota exceeded")
		case 2:
			<-ctx.Done()
			return errors.Join(errors.New("cancel not confirmed"), errCleanupFailed)
		default:
			<-ctx.Done()
			once.Do(func() { close(siblingDone) })
			return errors.New("canceled by sibling failure")
		}
	}

	_, _, err := f.Ensure(context.Background())
	require.Error(t, err)
	require.True(t, strings.HasPrefix(err.Error(), "catalog {"+testCatalog+"}"), err.Error())
	require.ErrorContains(t, err, "quota exceeded")
	require.NotContains(t, strings.SplitN(err.Error(), "\n", 2)[0], "canceled by sibling failure")
	require.ErrorIs(t, err, errCleanupFailed)
	require.ErrorContains(t, err, "cancel not confirmed")
}

func TestEnsureBuildTimeout(t *testing.T) {
	be := newFakeBackend()
	f := newTestFixture(t, be)
	f.buildTimeout = 50 * time.Millisecond
	be.execHook = func(ctx context.Context, stmt string) error {
		if strings.HasPrefix(stmt, "INSERT") {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}

	_, _, err := f.Ensure(context.Background())
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Equal(t, markerBuilding, parseMarker(be.catalogs[testCatalog].Comment).state)
}

func TestEnsureVerifyFailures(t *testing.T) {
	t.Run("row_count", func(t *testing.T) {
		be := newFakeBackend()
		f := newTestFixture(t, be)
		be.countOverride = map[string]string{"payment": "32098"}

		_, _, err := f.Ensure(context.Background())
		require.ErrorContains(t, err, "table {payment} has 32098 rows, want 16049")
		require.Equal(t, markerBuilding, parseMarker(be.catalogs[testCatalog].Comment).state)
	})

	t.Run("replaced", func(t *testing.T) {
		be := newFakeBackend()
		f := newTestFixture(t, be)
		be.execHook = func(_ context.Context, stmt string) error {
			if strings.HasPrefix(stmt, "SELECT '") {
				be.mu.Lock()
				be.catalogs[testCatalog].CreatedAt = be.createdAt.Add(time.Second)
				be.mu.Unlock()
			}
			return nil
		}

		_, _, err := f.Ensure(context.Background())
		require.ErrorContains(t, err, "replaced or changed during the build")
	})
}

func TestEnsureReplacedBeforeBuild(t *testing.T) {
	be := newFakeBackend()
	f := newTestFixture(t, be)
	// Someone replaces the new catalog with an unmarked one before the
	// build reads it back.
	be.onGet = func(name string, n int) {
		if n == 2 {
			be.mu.Lock()
			be.catalogs[name].Comment = "made by hand"
			be.mu.Unlock()
		}
	}

	_, _, err := f.Ensure(context.Background())
	require.ErrorContains(t, err, "replaced or changed after it was created")
	for _, call := range be.callLog() {
		require.NotContains(t, call, "exec", "nothing may be built into a replaced catalog")
	}
}

func TestEnsureMarkCompleteReconciles(t *testing.T) {
	be := newFakeBackend()
	f := newTestFixture(t, be)
	be.setCommentErr = errors.New("response lost") // But the write took effect.

	_, _, err := f.Ensure(context.Background())
	require.NoError(t, err)

	be = newFakeBackend()
	f = newTestFixture(t, be)
	be.setCommentErr = errors.New("write failed")
	be.setCommentNoApply = true

	_, _, err = f.Ensure(context.Background())
	require.ErrorContains(t, err, "write failed")
	require.Equal(t, markerBuilding, parseMarker(be.catalogs[testCatalog].Comment).state)
}

func TestEnsureRunCatalogBuildingFailsFast(t *testing.T) {
	be := newFakeBackend()
	cfg, err := ParseLocation(testLoc + "?catalog=sq_test_run_gh1_1")
	require.NoError(t, err)
	f, err := newFixture(cfg, be)
	require.NoError(t, err)
	f.lockDir = tu.TempDir(t)
	f.log = slog.New(slog.DiscardHandler)
	be.catalogs["sq_test_run_gh1_1"] = &catalogInfo{
		Name: "sq_test_run_gh1_1", Comment: buildingComment(time.Now()), CreatedAt: be.createdAt,
	}

	start := time.Now()
	_, _, err = f.Ensure(context.Background())
	require.ErrorContains(t, err, "build failed or was interrupted")
	require.Less(t, time.Since(start), time.Second, "a dead run catalog must not be waited for")
	require.Empty(t, be.mutations())
}

func TestEnsureCreateLoopBounded(t *testing.T) {
	be := newFakeBackend()
	be.existsButHidden = true
	f := newTestFixture(t, be)

	_, _, err := f.Ensure(context.Background())
	require.ErrorContains(t, err, "exists but cannot be read")
	var creates int
	for _, call := range be.callLog() {
		if strings.HasPrefix(call, "create ") {
			creates++
		}
	}
	require.Equal(t, 2, creates)
}

func TestEnsureTwoFixturesShareBuild(t *testing.T) {
	be := newFakeBackend()
	f1 := newTestFixture(t, be)
	f2 := newTestFixture(t, be) // A separate lock dir.

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, f := range []*Fixture{f1, f2} {
		wg.Go(func() {
			_, _, errs[i] = f.Ensure(context.Background())
		})
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])

	var schemas int
	for _, call := range be.callLog() {
		if strings.HasPrefix(call, "exec CREATE SCHEMA") {
			schemas++
		}
	}
	require.Equal(t, 1, schemas, "the catalog must be built once")
}

func TestSweep(t *testing.T) {
	be := newFakeBackend()
	f := newTestFixture(t, be)
	now := time.Now()
	old, recent := now.Add(-7*time.Hour), now.Add(-time.Hour)
	ours := completeComment(f.hash)
	for _, c := range []catalogInfo{
		{Name: "sq_test_run_aaaa_1", Comment: ours, CreatedAt: old},
		{Name: "sq_test_run_aaaa_2", Comment: buildingComment(old), CreatedAt: old},
		{Name: "sq_test_run_aaaa_3", Comment: ours, CreatedAt: recent},
		{Name: "sq_test_run_aaaa_4", Comment: "made by hand", CreatedAt: old},
		{Name: "sq_test_run_aaaa_5", Comment: ours, CreatedAt: old},
		{Name: "sq_test_dev_neil", Comment: ours, CreatedAt: old},
		{Name: "workspace", Comment: "", CreatedAt: old},
	} {
		be.catalogs[c.Name] = &c
	}

	deleted, err := f.Sweep(context.Background(), 6*time.Hour, "sq_test_run_aaaa_5")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"sq_test_run_aaaa_1", "sq_test_run_aaaa_2"}, deleted)
	require.Contains(t, be.catalogs, "sq_test_run_aaaa_3")
	require.Contains(t, be.catalogs, "sq_test_run_aaaa_4")
	require.Contains(t, be.catalogs, "sq_test_run_aaaa_5")
	require.Contains(t, be.catalogs, "sq_test_dev_neil")

	// A catalog with no known creation time is never swept.
	be.catalogs["sq_test_run_aaaa_7"] = &catalogInfo{Name: "sq_test_run_aaaa_7", Comment: ours}
	deleted, err = f.Sweep(context.Background(), 6*time.Hour)
	require.NoError(t, err)
	require.NotContains(t, deleted, "sq_test_run_aaaa_7")

	// A catalog replaced between the listing and the delete is kept.
	be.catalogs["sq_test_run_aaaa_6"] = &catalogInfo{Name: "sq_test_run_aaaa_6", Comment: ours, CreatedAt: old}
	be.onGet = func(name string, _ int) {
		if name == "sq_test_run_aaaa_6" {
			be.mu.Lock()
			be.catalogs[name].CreatedAt = now
			be.mu.Unlock()
		}
	}
	deleted, err = f.Sweep(context.Background(), 6*time.Hour)
	require.NoError(t, err)
	require.NotContains(t, deleted, "sq_test_run_aaaa_6")
	be.onGet = nil

	// A short olderThan never takes a build that may still be running: a
	// building catalog is kept until it is old enough to be abandoned.
	young, stale := now.Add(-2*time.Second), now.Add(-f.abandonAfter-time.Minute)
	be.catalogs["sq_test_run_aaaa_8"] = &catalogInfo{
		Name: "sq_test_run_aaaa_8", Comment: buildingComment(young), CreatedAt: young,
	}
	be.catalogs["sq_test_run_aaaa_9"] = &catalogInfo{
		Name: "sq_test_run_aaaa_9", Comment: buildingComment(stale), CreatedAt: stale,
	}
	// A build must look abandoned by both its created_at and its marker:
	// either can come from a clock that runs slow.
	be.catalogs["sq_test_run_aaaa_10"] = &catalogInfo{
		Name: "sq_test_run_aaaa_10", Comment: buildingComment(young), CreatedAt: stale,
	}
	be.catalogs["sq_test_run_aaaa_11"] = &catalogInfo{
		Name: "sq_test_run_aaaa_11", Comment: buildingComment(stale), CreatedAt: young,
	}
	// A marker from a clock hours fast is ignored, or the catalog would
	// never look abandoned.
	be.catalogs["sq_test_run_aaaa_12"] = &catalogInfo{
		Name: "sq_test_run_aaaa_12", Comment: buildingComment(now.Add(3 * time.Hour)), CreatedAt: stale,
	}
	deleted, err = f.Sweep(context.Background(), time.Second)
	require.NoError(t, err)
	require.NotContains(t, deleted, "sq_test_run_aaaa_8")
	require.Contains(t, deleted, "sq_test_run_aaaa_9")
	require.NotContains(t, deleted, "sq_test_run_aaaa_10")
	require.NotContains(t, deleted, "sq_test_run_aaaa_11")
	require.Contains(t, deleted, "sq_test_run_aaaa_12")
}

func TestDrop(t *testing.T) {
	be := newFakeBackend()
	f := newTestFixture(t, be)
	ctx := context.Background()

	require.NoError(t, f.Drop(ctx, "sq_test_run_missing"))

	be.catalogs["sq_test_run_x"] = &catalogInfo{Name: "sq_test_run_x", Comment: completeComment("12345678")}
	require.NoError(t, f.Drop(ctx, "sq_test_run_x"))
	require.NotContains(t, be.catalogs, "sq_test_run_x")

	be.catalogs["sq_test_hand"] = &catalogInfo{Name: "sq_test_hand", Comment: "made by hand"}
	require.ErrorContains(t, f.Drop(ctx, "sq_test_hand"), "not a fixture catalog")
	require.Contains(t, be.catalogs, "sq_test_hand")

	n := len(be.callLog())
	require.Error(t, f.Drop(ctx, "workspace"))
	require.Len(t, be.callLog(), n, "an invalid name must make no call")
}

func TestGate(t *testing.T) {
	t.Run("once", func(t *testing.T) {
		var g gate
		var builds atomic.Int32
		mk := func() (*Fixture, error) {
			builds.Add(1)
			return newTestFixture(t, newFakeBackend()), nil
		}
		var wg sync.WaitGroup
		for range 5 {
			wg.Go(func() {
				catalog, _, err := g.ensure(context.Background(), mk)
				require.NoError(t, err)
				require.Equal(t, testCatalog, catalog)
			})
		}
		wg.Wait()
		require.Equal(t, int32(1), builds.Load())
	})

	t.Run("error_memoized", func(t *testing.T) {
		var g gate
		mk := func() (*Fixture, error) { return nil, errors.New("not configured") }
		_, _, err := g.ensure(context.Background(), mk)
		require.ErrorContains(t, err, "not configured")
		_, _, err = g.ensure(context.Background(), func() (*Fixture, error) {
			t.Fatal("must not run again")
			return nil, errors.New("unreachable")
		})
		require.ErrorContains(t, err, "not configured")
	})

	t.Run("canceled_first_caller", func(t *testing.T) {
		var g gate
		release := make(chan struct{})
		be := newFakeBackend()
		be.execHook = func(context.Context, string) error {
			<-release
			return nil
		}
		mk := func() (*Fixture, error) { return newTestFixture(t, be), nil }

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, _, err := g.ensure(ctx, mk)
		require.ErrorIs(t, err, context.Canceled, "the canceled caller returns early")

		close(release)
		catalog, _, err := g.ensure(context.Background(), mk)
		require.NoError(t, err, "the build was not canceled with the first caller")
		require.Equal(t, testCatalog, catalog)
	})
}

// newRunTestFixture returns a fixture using be, with the run catalog name
// sq_test_run_gh1_1, as CI passes it, and short timings.
func newRunTestFixture(t *testing.T, be backend) *Fixture {
	t.Helper()
	cfg, err := ParseLocation(testLoc + "?catalog=" + testRunCatalog)
	require.NoError(t, err)
	f, err := newFixture(cfg, be)
	require.NoError(t, err)
	f.lockDir = tu.TempDir(t)
	f.lockTimeout = 2 * time.Second
	f.pollEvery = 10 * time.Millisecond
	f.log = slog.New(slog.DiscardHandler)
	return f
}

const testRunCatalog = "sq_test_run_gh1_1"

// TestRunGroupsStoppedBeforeStart checks that runGroups reports ctx's error,
// not success, when ctx ends before it starts every group.
func TestRunGroupsStoppedBeforeStart(t *testing.T) {
	be := newFakeBackend()
	f := newTestFixture(t, be)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := f.runGroups(ctx, testCatalog, [][]stmt{{{File: "x.sql", SQL: "SELECT 1"}}})
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "1 of 1 statement groups not run")
	require.Zero(t, be.submits.Load())
}

// TestEnsureRunCatalogFailedBuildKept checks that a run catalog whose build
// fails stays marked as building, so that a sibling test process of the same
// invocation, which shares its name, fails fast instead of rebuilding it.
func TestEnsureRunCatalogFailedBuildKept(t *testing.T) {
	be := newFakeBackend()
	f := newRunTestFixture(t, be)
	be.execHook = func(_ context.Context, stmt string) error {
		if strings.HasPrefix(stmt, "INSERT") {
			return errors.New("quota exceeded")
		}
		return nil
	}

	_, _, err := f.Ensure(context.Background())
	require.ErrorContains(t, err, "quota exceeded")
	require.Equal(t, markerBuilding, parseMarker(be.catalogs[testRunCatalog].Comment).state)
	require.NotContains(t, be.mutations(), "delete "+testRunCatalog)

	sibling := newRunTestFixture(t, be)
	sibling.lockDir = f.lockDir
	_, _, err = sibling.Ensure(context.Background())
	require.ErrorContains(t, err, "build failed or was interrupted")
	var creates int
	for _, call := range be.callLog() {
		if strings.HasPrefix(call, "create ") {
			creates++
		}
	}
	require.Equal(t, 1, creates, "the sibling must not rebuild the catalog")
}

// TestEnsureWaitHonorsContext checks that a caller waiting for another
// Ensure in the same process returns when its ctx ends.
func TestEnsureWaitHonorsContext(t *testing.T) {
	be := newFakeBackend()
	f := newTestFixture(t, be)
	ensureSem <- struct{}{} // Another Ensure is running.
	defer func() { <-ensureSem }()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := f.Ensure(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), time.Second)
	require.Empty(t, be.callLog())
}

// TestEnsureConcurrentCallers checks that concurrent Ensure calls in one
// process share one build of a run catalog. The lock file cannot order them
// (it is per process), and a second caller that saw the first's build in
// progress would report it as interrupted.
func TestEnsureConcurrentCallers(t *testing.T) {
	be := newFakeBackend()
	f := newRunTestFixture(t, be)
	be.execHook = func(_ context.Context, stmt string) error {
		if strings.HasPrefix(stmt, "INSERT") {
			time.Sleep(5 * time.Millisecond) // Keep the build in progress.
		}
		return nil
	}

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() { _, _, errs[i] = f.Ensure(context.Background()) })
	}
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err, "caller %d", i)
	}

	var schemas int
	for _, call := range be.callLog() {
		if strings.HasPrefix(call, "exec CREATE SCHEMA") {
			schemas++
		}
	}
	require.Equal(t, 1, schemas, "the catalog must be built once")
}
