package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tuning"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// retryCtx returns a context whose options set tuning.OptMaxRetryInterval to
// d.
func retryCtx(d time.Duration) context.Context {
	return options.NewContext(context.Background(), options.Options{tuning.OptMaxRetryInterval.Key(): d})
}

// binTable returns the SHOW CREATE TABLE reader and columns of a table
// whose VARBINARY(4) column bin has the default X'610062', which the catalog
// stores as 0x61. The reader fails with a MySQL error numbered code for its
// first failures calls, and counts its calls in calls.
func binTable(code uint16, failures int, calls *int) (func(string) func(context.Context) (string, error),
	*metadata.Column, []exactDefault,
) {
	return binTableErr(&mysql.MySQLError{Number: code}, failures, calls)
}

// binTableErr is binTable, with the reader failing with err.
func binTableErr(err error, failures int, calls *int) (func(string) func(context.Context) (string, error),
	*metadata.Column, []exactDefault,
) {
	col := &metadata.Column{Name: "bin", DefaultValue: "0x61"}
	cols := []exactDefault{{col: col, dataType: "varbinary", columnType: "varbinary(4)", catalog: "0x61"}}
	read := func(string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) {
			*calls++
			if *calls <= failures {
				return "", errw(err)
			}
			return "CREATE TABLE `t` (\n  `bin` varbinary(4) DEFAULT 0x610062\n) ENGINE=InnoDB", nil
		}
	}
	return read, col, cols
}

// TestSetTablesExactDefaults_retry checks that a table's SHOW CREATE TABLE
// read is retried on both too-many-connections errors, and that a failure
// that outlasts the retry budget is returned rather than leaving the
// catalog's truncated default. It needs no database.
func TestSetTablesExactDefaults_retry(t *testing.T) {
	for _, code := range []uint16{errNumConCount, errNumUserConCount} {
		t.Run(fmt.Sprintf("transient_%d", code), func(t *testing.T) {
			var calls int
			read, col, cols := binTable(code, 1, &calls)
			err := setTablesExactDefaults(retryCtx(time.Second), map[string][]exactDefault{"t": cols}, read)
			require.NoError(t, err)
			require.Equal(t, 2, calls)
			require.Equal(t, "0x610062", col.DefaultValue)
		})

		t.Run(fmt.Sprintf("persistent_%d", code), func(t *testing.T) {
			var calls int
			read, col, cols := binTable(code, 1000, &calls)
			err := setTablesExactDefaults(retryCtx(150*time.Millisecond), map[string][]exactDefault{"t": cols}, read)
			require.Error(t, err)
			require.True(t, hasErrCode(err, code))
			require.Greater(t, calls, 1)
			require.Equal(t, "0x61", col.DefaultValue)
		})
	}
}

// TestSetTablesExactDefaults_userLimit checks that an account's
// MAX_USER_CONNECTIONS error (1226) on a table's SHOW CREATE TABLE read is
// retried whatever the server's lc_messages language, with messages from
// MySQL 8.4.13. It needs no database.
func TestSetTablesExactDefaults_userLimit(t *testing.T) {
	for lang, msg := range map[string]string{
		"en": "User 'capped' has exceeded the 'max_user_connections' resource (current value: 1)",
		"de": "Benutzer 'capped' hat die Ressourcenbeschränkung 'max_user_connections' überschritten " +
			"(aktueller Wert: 1)",
		"es": "Usuario 'capped' ha excedido el recurso 'max_user_connections' (actual valor: 1)",
	} {
		t.Run(lang, func(t *testing.T) {
			var calls int
			read, col, cols := binTableErr(&mysql.MySQLError{Number: errNumUserLimitReached, Message: msg}, 1, &calls)
			err := setTablesExactDefaults(retryCtx(time.Second), map[string][]exactDefault{"t": cols}, read)
			require.NoError(t, err)
			require.Equal(t, 2, calls)
			require.Equal(t, "0x610062", col.DefaultValue)
		})
	}
}

// TestSetTablesExactDefaults_budget checks the source path's retries: a
// table's read has its own retry budget, so that a slow catalog scan before
// it doesn't use up the budget of the retry around the scan, and a failure
// that outlasts the read's budget doesn't rerun the scan. It needs no
// database.
func TestSetTablesExactDefaults_budget(t *testing.T) {
	t.Run("slow_scan", func(t *testing.T) {
		ctx := retryCtx(50 * time.Millisecond)
		var scans, calls int
		read, col, cols := binTable(errNumConCount, 1, &calls)
		err := doRetry(ctx, func() error {
			scans++
			time.Sleep(100 * time.Millisecond) // The scan outlasts the budget.
			return setTablesExactDefaults(ctx, map[string][]exactDefault{"t": cols}, read)
		})
		require.NoError(t, err)
		require.Equal(t, 1, scans)
		require.Equal(t, 2, calls)
		require.Equal(t, "0x610062", col.DefaultValue)
	})

	t.Run("persistent_not_compounded", func(t *testing.T) {
		// The scan's retry has a budget far longer than the read's, so that
		// it would rerun the scan if it retried the read's failure.
		outerCtx := retryCtx(5 * time.Second)
		innerCtx := retryCtx(100 * time.Millisecond)
		var scans, calls int
		read, _, cols := binTable(errNumUserConCount, 1000, &calls)
		err := doRetry(outerCtx, func() error {
			scans++
			return setTablesExactDefaults(innerCtx, map[string][]exactDefault{"t": cols}, read)
		})
		require.Error(t, err)
		require.True(t, hasErrCode(err, errNumUserConCount))
		var re *retriedError
		require.True(t, errors.As(err, &re))
		require.Equal(t, 1, scans, "the scan is not rerun for a read that has used its budget")
	})

	// The caller cancels during the read's last attempt, which fails after
	// the budget is spent: the cancellation is returned, not the failure.
	t.Run("canceled_last_attempt", func(t *testing.T) {
		ctx, cancel := context.WithCancel(retryCtx(10 * time.Millisecond))
		defer cancel()
		var calls int
		read, _, cols := binTable(errNumConCount, 1000, &calls)
		read2 := func(tblName string) func(context.Context) (string, error) {
			r := read(tblName)
			return func(ctx context.Context) (string, error) {
				time.Sleep(30 * time.Millisecond)
				cancel()
				return r(ctx)
			}
		}
		err := setTablesExactDefaults(ctx, map[string][]exactDefault{"t": cols}, read2)
		require.ErrorIs(t, err, context.Canceled)
		var re *retriedError
		require.False(t, errors.As(err, &re))
	})

	t.Run("other_tables_not_reread", func(t *testing.T) {
		var okCalls, failCalls int
		okRead, okCol, okCols := binTable(0, 0, &okCalls)
		failRead, failCol, failCols := binTable(errNumConCount, 1, &failCalls)
		read := func(tblName string) func(context.Context) (string, error) {
			if tblName == "fails_once" {
				return failRead(tblName)
			}
			return okRead(tblName)
		}
		err := setTablesExactDefaults(retryCtx(time.Second),
			map[string][]exactDefault{"ok": okCols, "fails_once": failCols}, read)
		require.NoError(t, err)
		require.Equal(t, 1, okCalls)
		require.Equal(t, 2, failCalls)
		require.Equal(t, "0x610062", okCol.DefaultValue)
		require.Equal(t, "0x610062", failCol.DefaultValue)
	})

	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(retryCtx(time.Second))
		var calls int
		read, col, cols := binTable(errNumConCount, 1000, &calls)
		read2 := func(tblName string) func(context.Context) (string, error) {
			r := read(tblName)
			return func(ctx context.Context) (string, error) {
				cancel()
				return r(ctx)
			}
		}
		err := setTablesExactDefaults(ctx, map[string][]exactDefault{"t": cols}, read2)
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, 1, calls)
		require.Equal(t, "0x61", col.DefaultValue)
	})
}

// TestScanThenSetExactDefaults checks the source path's order: the catalog
// scan and row counts are retried first, and the SHOW CREATE TABLE reads
// follow once they have succeeded, so that a slow read can't use up the
// retry budget of a row count that fails, and a retried count doesn't repeat
// the reads. It needs no database.
func TestScanThenSetExactDefaults(t *testing.T) {
	noCounts := func() error { return nil }

	t.Run("slow_read_count_retry", func(t *testing.T) {
		// The budget leaves room for the count's retry however the test is
		// scheduled, and the read takes longer than all of it.
		const budget = 500 * time.Millisecond
		ctx := retryCtx(budget)
		var scans, counts, reads int
		var scanCols []*metadata.Column
		var read func(string) func(context.Context) (string, error)
		err := scanThenSetExactDefaults(ctx,
			func() (map[string][]exactDefault, error) {
				// Each scan returns new columns, as getAllTblMetas does.
				scans++
				var col *metadata.Column
				var cols []exactDefault
				read, col, cols = binTable(0, 0, &reads)
				scanCols = append(scanCols, col)
				return map[string][]exactDefault{"t": cols}, nil
			},
			func() error {
				counts++
				if counts == 1 {
					return errw(&mysql.MySQLError{Number: errNumConCount})
				}
				return nil
			},
			func(tblName string) func(context.Context) (string, error) {
				r := read(tblName)
				return func(ctx context.Context) (string, error) {
					time.Sleep(2 * budget)
					return r(ctx)
				}
			})
		require.NoError(t, err)
		require.Equal(t, 2, scans)
		require.Equal(t, 2, counts)
		require.Equal(t, 1, reads, "the read isn't repeated by the count's retry")
		require.Equal(t, "0x61", scanCols[0].DefaultValue, "the first scan's columns are discarded")
		require.Equal(t, "0x610062", scanCols[1].DefaultValue, "the last scan's columns are set")
	})

	t.Run("read_retry_not_scan", func(t *testing.T) {
		var scans, reads int
		read, col, cols := binTable(errNumConCount, 1, &reads)
		err := scanThenSetExactDefaults(retryCtx(time.Second), func() (map[string][]exactDefault, error) {
			scans++
			return map[string][]exactDefault{"t": cols}, nil
		}, noCounts, read)
		require.NoError(t, err)
		require.Equal(t, 1, scans)
		require.Equal(t, 2, reads)
		require.Equal(t, "0x610062", col.DefaultValue)
	})

	t.Run("scan_fails", func(t *testing.T) {
		var reads int
		read, _, _ := binTable(0, 0, &reads)
		err := scanThenSetExactDefaults(retryCtx(time.Second), func() (map[string][]exactDefault, error) {
			return nil, errw(&mysql.MySQLError{Number: errNumTableNotExist})
		}, noCounts, read)
		require.Error(t, err)
		require.Equal(t, 0, reads)
	})
}

// TestDoRetry_cause checks that doRetry returns ctx's cause if ctx ends
// during an attempt, whatever the attempt returned. It needs no database.
func TestDoRetry_cause(t *testing.T) {
	cause := errors.New("inspect canceled")
	for name, fnErr := range map[string]error{
		"generic_canceled": errz.Err(context.Canceled),
		"too_many":         errw(&mysql.MySQLError{Number: errNumConCount}),
		"other":            errw(&mysql.MySQLError{Number: 1142}),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(retryCtx(time.Second))
			err := doRetry(ctx, func() error {
				cancel(cause)
				return fnErr
			})
			require.ErrorIs(t, err, cause)
			require.Contains(t, fmt.Sprintf("%+v", err), "mysql.go", "the cause has a stack trace")
		})
	}

	// fn's error wraps the cause: it's returned as is, with its stack trace.
	for name, mkCause := range map[string]func() (context.Context, func()){
		"canceled": func() (context.Context, func()) {
			ctx, cancel := context.WithCancel(retryCtx(time.Second))
			return ctx, cancel
		},
		"custom": func() (context.Context, func()) {
			ctx, cancel := context.WithCancelCause(retryCtx(time.Second))
			return ctx, func() { cancel(cause) }
		},
	} {
		t.Run("wrapped_"+name, func(t *testing.T) {
			ctx, cancel := mkCause()
			var fnErr error
			err := doRetry(ctx, func() error {
				cancel()
				fnErr = errz.Wrap(context.Cause(ctx), "read column defaults")
				return fnErr
			})
			require.Same(t, fnErr, err)
			require.ErrorIs(t, err, context.Cause(ctx))
			require.Equal(t, fmt.Sprintf("%+v", fnErr), fmt.Sprintf("%+v", err))
		})
	}
}

// TestIsRetryable checks which errors doRetry retries. It needs no database.
func TestIsRetryable(t *testing.T) {
	require.True(t, isRetryable(errw(&mysql.MySQLError{Number: errNumConCount})))
	require.True(t, isRetryable(errw(&mysql.MySQLError{Number: errNumUserConCount})))
	require.False(t, isRetryable(errw(&mysql.MySQLError{Number: errNumTableNotExist})))
	require.False(t, isRetryable(&retriedError{error: errw(&mysql.MySQLError{Number: errNumConCount})}))
	require.False(t, isRetryable(nil))
}

// TestIsRetryable_userLimit checks which ER_USER_LIMIT_REACHED (1226) errors
// are retried: an account's MAX_USER_CONNECTIONS, but not an hourly limit,
// in any lc_messages language. The messages are from MySQL 8.4.13 and
// MariaDB 12.3.4, for users capped (WITH MAX_USER_CONNECTIONS 1) and quota
// (WITH MAX_QUERIES_PER_HOUR 1). It needs no database.
func TestIsRetryable_userLimit(t *testing.T) {
	testCases := []struct {
		name, msg string
		want      bool
	}{
		{
			name: "mysql_en", want: true,
			msg: "User 'capped' has exceeded the 'max_user_connections' resource (current value: 1)",
		},
		{
			name: "mysql_de", want: true,
			msg: "Benutzer 'capped' hat die Ressourcenbeschränkung 'max_user_connections' überschritten " +
				"(aktueller Wert: 1)",
		},
		{
			name: "mysql_es", want: true,
			msg: "Usuario 'capped' ha excedido el recurso 'max_user_connections' (actual valor: 1)",
		},
		{
			name: "mysql_it", want: true,
			msg: "L'utente 'capped' ha ecceduto la risorsa 'max_user_connections' (valore corrente: 1)",
		},
		{
			name: "mysql_sv", want: true,
			msg: "Användare 'capped' har överskridit 'max_user_connections' (nuvarande värde: 1)",
		},
		{
			name: "mariadb_es", want: true,
			msg: "El usuario 'capped' ha excedido el recurso 'max_user_connections' (valor actual: 1)",
		},
		{
			name: "mariadb_ja", want: true,
			msg: "ユーザー 'capped' はリソースの上限 'max_user_connections' に達しました。(現在値: 1)",
		},
		{
			name: "mariadb_ru", want: true,
			msg: "Пользователь 'capped' превысил использование ресурса 'max_user_connections' " +
				"(текущее значение: 1)",
		},
		{name: "mysql_en_quota", msg: "User 'quota' has exceeded the 'max_questions' resource (current value: 1)"},
		{
			name: "mysql_de_quota",
			msg:  "Benutzer 'quota' hat die Ressourcenbeschränkung 'max_questions' überschritten (aktueller Wert: 1)",
		},
		{name: "mysql_es_quota", msg: "Usuario 'quota' ha excedido el recurso 'max_questions' (actual valor: 1)"},
		{
			name: "mariadb_de_quota",
			msg: "Benutzer 'quota' hat die Ressourcenbeschränkung 'max_queries_per_hour' überschritten " +
				"(aktueller Wert: 1)",
		},
		// The user name can't make an hourly limit look like the connection
		// cap, in any language.
		{
			name: "user_named_cap_en",
			msg:  "User 'max_user_connections' has exceeded the 'max_questions' resource (current value: 1)",
		},
		{
			name: "user_named_cap_es",
			msg:  "Usuario 'max_user_connections' ha excedido el recurso 'max_questions' (actual valor: 1)",
		},
		{
			name: "user_with_quotes",
			msg: "User 'x' has exceeded the 'max_user_connections' resource' has exceeded the " +
				"'max_questions' resource (current value: 1)",
		},
		{name: "no_quotes", msg: "User limit reached"},
		{name: "one_quote", msg: "User 'capped"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := errw(&mysql.MySQLError{Number: errNumUserLimitReached, Message: tc.msg})
			require.Equal(t, tc.want, isRetryable(err))
		})
	}
}

type busyPropertiesDB struct{ sqlz.DB }

func (busyPropertiesDB) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	return nil, &mysql.MySQLError{Number: errNumConCount, Message: "Too many connections"}
}

// TestDBPropertiesRetryInterval checks the same driver path used by inspect and diff.
func TestDBPropertiesRetryInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := retryCtx(time.Second)
		d := &driveri{}
		for _, tc := range []struct {
			opts options.Options
			want time.Duration
		}{
			{options.Options{tuning.OptMaxRetryInterval.Key(): 5 * time.Millisecond}, 5 * time.Millisecond},
			{nil, time.Second},
		} {
			g := &grip{drvr: d, src: &source.Source{Options: tc.opts}}
			start := time.Now()
			_, err := g.SQLDriver().DBProperties(ctx, busyPropertiesDB{})
			require.Error(t, err)
			require.True(t, hasErrCode(err, errNumConCount))
			require.Equal(t, tc.want, time.Since(start))
		}
	})
}

// TestSourceOptionsContext checks that the metadata loaders' options, such
// as the retry budget, are the source's over the global ones. It needs no
// database.
func TestSourceOptionsContext(t *testing.T) {
	key := tuning.OptMaxRetryInterval.Key()
	global := options.NewContext(context.Background(), options.Options{key: time.Second})

	testCases := []struct {
		name string
		ctx  context.Context
		src  options.Options
		want time.Duration
	}{
		{
			name: "source_over_global", ctx: global, src: options.Options{key: 5 * time.Millisecond},
			want: 5 * time.Millisecond,
		},
		{name: "global", ctx: global, want: time.Second},
		{
			name: "source_only", ctx: context.Background(), src: options.Options{key: 7 * time.Millisecond},
			want: 7 * time.Millisecond,
		},
		{name: "default", ctx: context.Background(), want: tuning.OptMaxRetryInterval.Default()},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := sourceOptionsContext(tc.ctx, &source.Source{Handle: "@my", Options: tc.src})
			require.Equal(t, tc.want, tuning.OptMaxRetryInterval.Get(options.FromContext(ctx)))
		})
	}
}

// TestDefAgrees checks the column type and character set check on a column
// definition from SHOW CREATE TABLE. It needs no database.
func TestDefAgrees(t *testing.T) {
	testCases := []struct {
		name, dataType, columnType, charset, def, tblCharset string
		want                                                 bool
	}{
		{
			name: "varchar_table_charset", dataType: "varchar", columnType: "varchar(10)", charset: "utf8mb4",
			def: "varchar(10) DEFAULT 'a'", tblCharset: "utf8mb4", want: true,
		},
		{
			name: "varchar_column_charset", dataType: "varchar", columnType: "varchar(10)", charset: "utf16",
			def: "varchar(10) CHARACTER SET utf16 COLLATE utf16_general_ci DEFAULT 0x0061", tblCharset: "utf8mb4",
			want: true,
		},
		{
			name: "utf8_is_utf8mb3", dataType: "char", columnType: "char(3)", charset: "utf8mb3",
			def: "char(3) CHARACTER SET utf8 DEFAULT 'a'", tblCharset: "utf8mb4", want: true,
		},
		{
			name: "other_charset", dataType: "varchar", columnType: "varchar(10)", charset: "utf16",
			def: "varchar(10) CHARACTER SET utf32 DEFAULT 0x00000061", tblCharset: "utf8mb4",
		},
		{
			name: "other_table_charset", dataType: "varchar", columnType: "varchar(10)", charset: "latin1",
			def: "varchar(10) DEFAULT 'a'", tblCharset: "utf8mb4",
		},
		{
			name: "charset_in_comment", dataType: "varchar", columnType: "varchar(10)", charset: "utf8mb4",
			def: "varchar(10) DEFAULT 'a' COMMENT ' CHARACTER SET latin1'", tblCharset: "utf8mb4", want: true,
		},
		{
			name: "other_type", dataType: "varchar", columnType: "varchar(10)", charset: "utf16",
			def: "varbinary(4) DEFAULT 0xD83CDF4B", tblCharset: "utf8mb4",
		},
		{
			name: "other_length", dataType: "varchar", columnType: "varchar(10)", charset: "utf8mb4",
			def: "varchar(100) DEFAULT 'a'", tblCharset: "utf8mb4",
		},
		{
			name: "binary", dataType: "varbinary", columnType: "varbinary(4)",
			def: "varbinary(4) NOT NULL DEFAULT 0x61", tblCharset: "utf8mb4", want: true,
		},
		{
			name: "binary_now_text", dataType: "varbinary", columnType: "varbinary(4)",
			def: "varbinary(4) CHARACTER SET utf8mb4 DEFAULT 0x61", tblCharset: "utf8mb4",
		},
		// From MySQL 8.4.13: COLUMN_TYPE and SHOW CREATE TABLE both write
		// the value 'a🍋' as 'a?'.
		{
			name: "enum", dataType: "enum", columnType: "enum('a?','b?')", charset: "utf8mb4",
			def: "enum('a?','b?') DEFAULT 0x61F09F8D8B", tblCharset: "utf8mb4", want: true,
		},
		{
			name: "enum_projected", dataType: "enum", columnType: "enum('a?','b?')", charset: "utf8mb4",
			def: "enum('a🍋','b?') DEFAULT 0x61F09F8D8B", tblCharset: "utf8mb4", want: true,
		},
		{name: "missing", dataType: "varchar", columnType: "varchar(10)", charset: "utf8mb4", tblCharset: "utf8mb4"},
		// Under the ANSI sql_mode, SHOW CREATE TABLE writes no table options.
		{
			name: "ansi_no_table_charset", dataType: "varchar", columnType: "varchar(10)", charset: "utf8mb4",
			def: "varchar(10) DEFAULT 0x61F09F8D8B62", want: true,
		},
		{
			name: "ansi_binary_now_text", dataType: "varbinary", columnType: "varbinary(4)",
			def: "varbinary(4) CHARACTER SET utf8mb4 DEFAULT 0x61",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			c := exactDefault{dataType: tc.dataType, columnType: tc.columnType, charset: tc.charset}
			require.Equal(t, tc.want, c.defAgrees(tc.def, tc.tblCharset))
		})
	}
}

// TestDecodeCharset checks the decoding of a hex string default, as MySQL
// 8.4.13 writes 'a🍋b' in SHOW CREATE TABLE. It needs no database.
func TestDecodeCharset(t *testing.T) {
	testCases := []struct {
		charset string
		in      []byte
		want    string
		wantOK  bool
	}{
		{"utf16", []byte{0x00, 0x61, 0xD8, 0x3C, 0xDF, 0x4B, 0x00, 0x62}, "a🍋b", true},
		{"utf16le", []byte{0x61, 0x00, 0x3C, 0xD8, 0x4B, 0xDF, 0x62, 0x00}, "a🍋b", true},
		{"utf32", []byte{0, 0, 0, 0x61, 0, 1, 0xF3, 0x4B, 0, 0, 0, 0x62}, "a🍋b", true},
		// gb18030 is matched by gb18030Match, not decoded.
		{"gb18030", []byte{0x61, 0x94, 0x39, 0xB7, 0x33, 0x62}, "", false},
		// A literal U+FFFD is itself.
		{"utf16", []byte{0xFF, 0xFD}, "\uFFFD", true},
		{"utf16le", []byte{0xFD, 0xFF}, "\uFFFD", true},
		{"ucs2", []byte{0x00, 0x61}, "a", true},
		{"ucs2", []byte{0xD8, 0x3C, 0xDF, 0x4B}, "", false},
		{"utf16", []byte{0x00, 0x61, 0xD8, 0x3C, 0x00, 0x62}, "", false},
		{"utf16", []byte{0xDF, 0x4B}, "", false},
		{"utf16", []byte{0x00}, "", false},
		{"utf32", []byte{0, 0x11, 0, 0}, "", false},
		{"sjis", []byte{0x61}, "", false},
	}
	for _, tc := range testCases {
		got, ok := decodeCharset(tc.in, tc.charset)
		require.Equal(t, tc.wantOK, ok, "%s %x", tc.charset, tc.in)
		require.Equal(t, tc.want, got, "%s %x", tc.charset, tc.in)
	}
}

// TestTableCharset checks the table character set read from SHOW CREATE
// TABLE output. It needs no database.
func TestTableCharset(t *testing.T) {
	const cols = "CREATE TABLE `t` (\n  `a` varchar(10) COMMENT 'x\n) DEFAULT CHARSET=sjis'\n"
	testCases := []struct{ name, in, want string }{
		{name: "plain", in: cols + ") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci", want: "utf8mb4"},
		{
			name: "comment", in: cols + ") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COMMENT='notes DEFAULT CHARSET=latin1'",
			want: "utf8mb4",
		},
		{name: "comment_only", in: cols + ") COMMENT='x DEFAULT CHARSET=latin1'"},
		// Under the ANSI sql_mode, there are no table options.
		{name: "ansi", in: cols + ")"},
		{
			name: "tablespace",
			in: cols + ") /*!50100 TABLESPACE `ts DEFAULT CHARSET=latin1` */ ENGINE=InnoDB " +
				"DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_0900_ai_ci",
			want: "utf8mb4",
		},
		{
			name: "column_name_with_paren",
			in: "CREATE TABLE `t` (\n  `a\n) DEFAULT CHARSET=sjis` varchar(10)\n" +
				") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4",
			want: "utf8mb4",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tableCharset(tc.in))
		})
	}
}

// TestCatalogMatch checks the comparison of a default from SHOW CREATE TABLE
// with its catalog value. It needs no database.
func TestCatalogMatch(t *testing.T) {
	testCases := []struct {
		text, catalog string
		want          bool
	}{
		{"a🍋b", "a?b", true},
		{"a?b", "a?b", true},
		{"ab", "a?b", false},
		{"a🍋b", "a?", false},
		{"a🍋", "a?b", false},
		{"ḿ🍋", "ḿ?", true},
		// U+FFFD is compared as itself.
		{"\uFFFD🍋", "ḿ?", false},
		{"\uFFFD🍋", "x?", false},
		{"\uFFFD🍋", "\uFFFD?", true},
		{"\uFFFD", "", false},
		{"", "", true},
		{"日本", "日本", true},
		{"日本", "日木", false},
	}
	for _, tc := range testCases {
		require.Equal(t, tc.want, catalogMatch(tc.text, tc.catalog), "%q %q", tc.text, tc.catalog)
	}
}

// TestGB18030Match checks the comparison of a gb18030 default from SHOW
// CREATE TABLE with its catalog value. The byte sequences are MySQL 8.4.13's
// encoding of each character. It needs no database.
func TestGB18030Match(t *testing.T) {
	lemon := []byte{0x94, 0x39, 0xB7, 0x33} // 🍋
	cat := func(b ...[]byte) []byte {
		var all []byte
		for _, x := range b {
			all = append(all, x...)
		}
		return all
	}
	testCases := []struct {
		name    string
		b       []byte
		catalog string
		want    bool
	}{
		{name: "ascii_lemon", b: cat([]byte("a"), lemon, []byte("b")), catalog: "a?b", want: true},
		{name: "cjk", b: []byte{0xC8, 0xD5, 0xB1, 0xBE}, catalog: "日本", want: true},
		{name: "cjk_wrong", b: []byte{0xC8, 0xD5, 0xB1, 0xBE}, catalog: "日木"},
		// The three characters MySQL decodes differently than Go.
		{name: "m_acute", b: cat([]byte{0xA8, 0xBC}, lemon), catalog: "ḿ?", want: true},
		{name: "u_e7c7", b: []byte{0x81, 0x35, 0xF4, 0x37}, catalog: "\uE7C7", want: true},
		{name: "u_e7c7_not_m_acute", b: []byte{0x81, 0x35, 0xF4, 0x37}, catalog: "ḿ"},
		{name: "u_e5e5", b: []byte{0xA3, 0xA0}, catalog: "\uE5E5", want: true},
		{name: "u_e5e5_not_ideographic_space", b: []byte{0xA3, 0xA0}, catalog: "\u3000"},
		// GB18030's user-defined areas, which Go doesn't decode: each sequence
		// is one character.
		{name: "user_defined_e000", b: []byte{0xAA, 0xA1}, catalog: "\uE000", want: true},
		{name: "user_defined_e000_not_e001", b: []byte{0xAA, 0xA1}, catalog: "\uE001"},
		{name: "user_defined_e233", b: []byte{0xAF, 0xFE}, catalog: "\uE233", want: true},
		{name: "user_defined_e234", b: []byte{0xF8, 0xA1}, catalog: "\uE234", want: true},
		{name: "user_defined_e4c5", b: []byte{0xFE, 0xFE}, catalog: "\uE4C5", want: true},
		{name: "user_defined_e4c6", b: []byte{0xA1, 0x40}, catalog: "\uE4C6", want: true},
		{name: "user_defined_e505", b: []byte{0xA1, 0x80}, catalog: "\uE505", want: true},
		{name: "user_defined_e765", b: []byte{0xA7, 0xA0}, catalog: "\uE765", want: true},
		// MySQL's other private-use characters, outside those areas, which
		// match without being told apart.
		{name: "private_use_e766", b: []byte{0xA2, 0xAB}, catalog: "\uE766", want: true},
		{name: "private_use_e864", b: []byte{0xFE, 0xA0}, catalog: "\uE864", want: true},
		{name: "private_use_e864_not_e000", b: []byte{0xFE, 0xA0}, catalog: "\uE000"},
		// A sequence Go can't decode matches only a user-defined character.
		{name: "stale_x", b: cat([]byte{0xA8, 0xBC}, lemon), catalog: "x?"},
		{name: "stale_user_defined_x", b: []byte{0xAA, 0xA1}, catalog: "x"},
		{name: "stale_fffd", b: []byte{0xAA, 0xA1}, catalog: "\uFFFD"},
		// A literal U+FFFD.
		{name: "fffd", b: []byte{0x84, 0x31, 0xA4, 0x37}, catalog: "\uFFFD", want: true},
		{name: "fffd_not_any", b: []byte{0x84, 0x31, 0xA4, 0x37}, catalog: "x"},
		{name: "short", b: []byte{0xC8}, catalog: "日"},
		{name: "invalid_lead", b: []byte{0x80}, catalog: "?"},
		{name: "longer", b: []byte("ab"), catalog: "a"},
		{name: "shorter", b: []byte("a"), catalog: "ab"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, gb18030Match(tc.b, tc.catalog))
		})
	}
}

// TestAgrees_nonBMP checks that a default with a character outside the
// Basic Multilingual Plane doesn't agree with the catalog value of a column
// whose character set can't hold it, as when the table was replaced and
// SHOW CREATE TABLE, under the ANSI sql_mode, doesn't name the new character
// set. It needs no database.
func TestAgrees_nonBMP(t *testing.T) {
	lemon := []byte("a🍋b")
	testCases := []struct {
		charset string
		want    bool
	}{
		{"utf8mb4", true},
		{"utf8mb3", false},
		{"utf8", false},
		{"latin1", false},
	}
	for _, tc := range testCases {
		t.Run(tc.charset, func(t *testing.T) {
			c := exactDefault{dataType: "varchar", columnType: "varchar(10)", charset: tc.charset, catalog: "a?b"}
			require.Equal(t, tc.want, c.agrees(lemon, true))
		})
	}

	// The whole check, under the ANSI sql_mode: no table options, and no
	// CHARACTER SET for a column that has the table's.
	const ansi = "CREATE TABLE \"t\" (\n  \"e\" varchar(10) DEFAULT 0x61F09F8D8B62\n)"
	for _, tc := range testCases {
		t.Run("ansi_"+tc.charset, func(t *testing.T) {
			col := &metadata.Column{Name: "e", DefaultValue: "'a?b'"}
			cols := []exactDefault{{
				col: col, dataType: "varchar", columnType: "varchar(10)", charset: tc.charset, catalog: "a?b",
			}}
			require.NoError(t, setExactDefaults(context.Background(),
				func(context.Context) (string, error) { return ansi, nil }, "t", cols))
			want := "'a?b'"
			if tc.want {
				want = "'a🍋b'"
			}
			require.Equal(t, want, col.DefaultValue)
		})
	}
}

// TestSetExactDefaults_cause checks that if ctx ends during the SHOW CREATE
// TABLE read, its cause is returned, whatever the read returned, including
// an error that's otherwise tolerated. It needs no database.
func TestSetExactDefaults_cause(t *testing.T) {
	cause := errors.New("inspect canceled")
	for name, readErr := range map[string]error{
		"generic_canceled": errz.Err(context.Canceled),
		"table_dropped":    errw(&mysql.MySQLError{Number: errNumTableNotExist}),
		"access_denied":    errw(&mysql.MySQLError{Number: 1142}),
		"too_many":         errw(&mysql.MySQLError{Number: errNumConCount}),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(retryCtx(time.Second))
			var calls int
			_, col, cols := binTable(0, 0, &calls)
			read := func(string) func(context.Context) (string, error) {
				return func(context.Context) (string, error) {
					calls++
					cancel(cause)
					return "", readErr
				}
			}
			err := setTablesExactDefaults(ctx, map[string][]exactDefault{"t": cols}, read)
			require.ErrorIs(t, err, cause)
			require.Contains(t, fmt.Sprintf("%+v", err), "typefields.go", "the cause has a stack trace")
			require.Equal(t, 1, calls)
			require.Equal(t, "0x61", col.DefaultValue)
		})
	}

	// The read's error wraps the cause, as a read of a canceled context
	// does: it's returned as is, with its stack trace.
	t.Run("read_wraps_cause", func(t *testing.T) {
		ctx, cancel := context.WithCancel(retryCtx(time.Second))
		var calls int
		var readErr error
		_, col, cols := binTable(0, 0, &calls)
		read := func(string) func(context.Context) (string, error) {
			return func(ctx context.Context) (string, error) {
				calls++
				cancel()
				readErr = errz.Wrap(ctx.Err(), "read column defaults")
				return "", readErr
			}
		}
		err := setTablesExactDefaults(ctx, map[string][]exactDefault{"t": cols}, read)
		require.Same(t, readErr, err)
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, fmt.Sprintf("%+v", readErr), fmt.Sprintf("%+v", err))
		require.Equal(t, 1, calls)
		require.Equal(t, "0x61", col.DefaultValue)
	})
}

// TestRetriedError_format checks that a *retriedError formats as the error
// it wraps, so that %+v keeps its stack trace. It needs no database.
func TestRetriedError_format(t *testing.T) {
	inner := errw(&mysql.MySQLError{Number: errNumConCount, Message: "Too many connections"})
	err := &retriedError{error: inner}
	for _, verb := range []string{"%v", "%s", "%+v"} {
		require.Equal(t, fmt.Sprintf(verb, inner), fmt.Sprintf(verb, err), verb)
	}
	require.Contains(t, fmt.Sprintf("%+v", err), "retry_internal_test.go")
	require.Equal(t, inner.Error(), err.Error())
}
