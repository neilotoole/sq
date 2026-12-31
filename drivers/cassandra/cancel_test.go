package cassandra_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/cassandra"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/shutdown"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
)

// openProxied returns a proxy, and a connection through it. See cassandra.OpenCancelLimit.
func openProxied(t *testing.T, th *testh.Helper, limit time.Duration, grace *shutdown.Grace) (*proxy, *sql.DB) {
	t.Helper()
	loc := cassURL(t, th)
	p := newProxy(t, loc, nil)
	loc.Host = p.addr()
	return p, cassandra.OpenCancelLimit(t, loc.String(), limit, grace)
}

// execCanceled runs fn, and cancels its context once a client of p has sent text. The replies are
// held from then on, for the time that answerAfter says, or for good if that's zero.
func execCanceled(t *testing.T, p *proxy, text string, answerAfter time.Duration,
	fn func(ctx context.Context) error,
) error {
	t.Helper()
	p.holdReplies(text)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- fn(ctx) }()
	require.Eventually(t, func() bool { return p.received(text) }, 20*time.Second, time.Millisecond)
	cancel()
	if answerAfter > 0 {
		time.Sleep(answerAfter)
		p.holdReplies("")
	}
	return <-errCh
}

// TestCancel tests a write that's canceled once the server has it.
func TestCancel(t *testing.T) {
	t.Parallel()
	src := testh.New(t).Source(sakila.Cass)

	testCases := []struct {
		name  string
		query string // Its %s is the table.
		isDDL bool
	}{
		{name: "insert", query: "INSERT INTO %s (id, name) VALUES (1, ?)"},
		{name: "batch", query: "BEGIN BATCH INSERT INTO %s (id, name) VALUES (1, ?) APPLY BATCH"},
		{name: "ddl", query: "ALTER TABLE %s ADD ", isDDL: true},
	}
	for _, answers := range []bool{true, false} {
		for _, tc := range testCases {
			t.Run(tc.name+map[bool]string{true: "/completes", false: "/no_answer"}[answers], func(t *testing.T) {
				t.Parallel()
				th := testh.New(t)
				tbl := createTable(t, th, src, "(id int PRIMARY KEY, name text)")
				limit, answerAfter := 300*time.Millisecond, time.Duration(0)
				if answers {
					limit, answerAfter = time.Minute, 300*time.Millisecond
				}
				p, db := openProxied(t, th, limit, nil)

				// The text is in the statement itself, or in the value that's sent with it.
				text := "added_" + stringz.Uniq8()
				query := fmt.Sprintf(tc.query, tbl)
				var args []any
				if tc.isDDL {
					query += text + " int"
				} else {
					args = append(args, text)
				}
				err := execCanceled(t, p, text, answerAfter, func(ctx context.Context) error {
					_, err := db.ExecContext(ctx, query, args...)
					return err
				})
				if answers {
					require.NoError(t, err)
				} else {
					require.ErrorIs(t, err, context.Canceled)
					require.True(t, errz.Has[*driver.CanceledWriteError](err))
				}

				// The server completes the write either way.
				check, want := "SELECT count(*) FROM "+tbl, 1
				if tc.isDDL {
					check, want = "SELECT count("+text+") FROM "+tbl, 0
				}
				direct := th.OpenDB(src)
				require.Eventually(t, func() bool {
					var got int
					return direct.QueryRowContext(th.Context, check).Scan(&got) == nil && got == want
				}, 20*time.Second, 50*time.Millisecond)
			})
		}
	}
}

// TestCancel_Condition is like TestCancel, but for a write that returns a row.
func TestCancel_Condition(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	tbl := createTable(t, th, th.Source(sakila.Cass), "(id int PRIMARY KEY, name text)")
	p, db := openProxied(t, th, 300*time.Millisecond, nil)
	query := "INSERT INTO " + tbl + " (id, name) VALUES (?, ?) IF NOT EXISTS"

	rows, err := db.QueryContext(th.Context, query, int64(1), "a")
	require.NoError(t, err)
	require.True(t, rows.Next())
	require.NoError(t, rows.Close())

	text := "added_" + stringz.Uniq8()
	err = execCanceled(t, p, text, 0, func(ctx context.Context) error {
		rows, err := db.QueryContext(ctx, query, int64(2), text)
		if err == nil {
			err = rows.Err()
			_ = rows.Close()
		}
		return err
	})
	require.True(t, errz.Has[*driver.CanceledWriteError](err))
}

// TestCancel_NotSent tests that a write isn't sent if it's canceled while gocql prepares it.
func TestCancel_NotSent(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	src := th.Source(sakila.Cass)
	tbl := createTable(t, th, src, "(id int PRIMARY KEY, name text)")
	p, db := openProxied(t, th, time.Minute, nil)

	err := execCanceled(t, p, "INSERT INTO "+tbl, 0, func(ctx context.Context) error {
		_, err := db.ExecContext(ctx, "INSERT INTO "+tbl+" (id, name) VALUES (1, 'a')")
		return err
	})
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, errz.Has[*driver.CanceledWriteError](err))

	p.holdReplies("")
	time.Sleep(300 * time.Millisecond)
	require.Zero(t, th.RowCount(src, tbl))
}

// TestCancel_Rejected tests that the outcome is known if the server refuses the write.
func TestCancel_Rejected(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	tbl := createTable(t, th, th.Source(sakila.Cass), "(id int PRIMARY KEY, name text)")
	p, db := openProxied(t, th, time.Minute, nil)
	query := "ALTER TABLE " + tbl + " ADD name text"
	err := execCanceled(t, p, query, 100*time.Millisecond, func(ctx context.Context) error {
		_, err := db.ExecContext(ctx, query)
		return err
	})
	require.ErrorContains(t, err, "name")
	require.False(t, errz.Has[*driver.CanceledWriteError](err))
}

// TestCancel_Query tests that a canceled query isn't waited for.
func TestCancel_Query(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	p, db := openProxied(t, th, time.Minute, nil)
	err := execCanceled(t, p, "SELECT * FROM actor", 0, func(ctx context.Context) error {
		rows, err := db.QueryContext(ctx, "SELECT * FROM actor")
		if err == nil {
			err = rows.Err()
			_ = rows.Close()
		}
		return err
	})
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, errz.Has[*driver.CanceledWriteError](err))
}

// TestCancel_Hold tests that the driver asks for more time, and says what for.
func TestCancel_Hold(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	tbl := createTable(t, th, th.Source(sakila.Cass), "(id int PRIMARY KEY, name text)")
	grace := shutdown.New()
	msgs := make(chan string, 1)
	grace.SetNotify(func(msg string) { msgs <- msg })
	p, db := openProxied(t, th, 2*time.Second, grace)

	query := "ALTER TABLE " + tbl + " ADD a int"
	err := execCanceled(t, p, query, 0, func(ctx context.Context) error {
		context.AfterFunc(ctx, func() { _ = grace.Wait(nil) })
		_, err := db.ExecContext(ctx, query)
		return err
	})
	require.True(t, errz.Has[*driver.CanceledWriteError](err))
	select {
	case msg := <-msgs:
		require.Equal(t, "Waiting for Cassandra to finish the statement", msg)
	default:
		require.Fail(t, "no message")
	}
}

// TestCancel_Sending tests a write that's canceled while the server isn't reading it, and which is
// too large for the buffers of the network connection.
func TestCancel_Sending(t *testing.T) {
	t.Parallel()
	th := testh.New(t)
	tbl := createTable(t, th, th.Source(sakila.Cass), "(id int PRIMARY KEY, name text)")
	p, db := openProxied(t, th, 300*time.Millisecond, nil)
	require.NoError(t, db.PingContext(th.Context))

	text := "added_" + stringz.Uniq8()
	p.stallOnText(text)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		_, err := db.ExecContext(ctx, "INSERT INTO "+tbl+" (id, name) VALUES (1, ?)", text+strings.Repeat("a", 50<<20))
		errCh <- err
	}()
	require.Eventually(t, p.hasBlocked, 20*time.Second, time.Millisecond)
	time.Sleep(200 * time.Millisecond) // For the buffers to fill.
	cancel()
	select {
	case err := <-errCh:
		require.ErrorIs(t, err, context.Canceled)
		require.True(t, errz.Has[*driver.CanceledWriteError](err))
	case <-time.After(5 * time.Second):
		require.Fail(t, "the driver is still waiting")
	}
}
