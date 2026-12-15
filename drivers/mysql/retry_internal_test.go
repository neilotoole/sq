package mysql

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/options"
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
	col := &metadata.Column{Name: "bin", DefaultValue: "0x61"}
	cols := []exactDefault{{col: col, dataType: "varbinary", columnType: "varbinary(4)", catalog: "0x61"}}
	read := func(string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) {
			*calls++
			if *calls <= failures {
				return "", errw(&mysql.MySQLError{Number: code})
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

// TestIsRetryable checks which errors doRetry retries. It needs no database.
func TestIsRetryable(t *testing.T) {
	require.True(t, isRetryable(errw(&mysql.MySQLError{Number: errNumConCount})))
	require.True(t, isRetryable(errw(&mysql.MySQLError{Number: errNumUserConCount})))
	// Messages from MySQL 8.4.13 for an account's MAX_USER_CONNECTIONS and
	// MAX_QUERIES_PER_HOUR.
	require.True(t, isRetryable(errw(&mysql.MySQLError{
		Number:  errNumUserLimitReached,
		Message: "User 'capped' has exceeded the 'max_user_connections' resource (current value: 1)",
	})))
	require.False(t, isRetryable(errw(&mysql.MySQLError{
		Number:  errNumUserLimitReached,
		Message: "User 'capped' has exceeded the 'max_questions' resource (current value: 1)",
	})))
	// The user name can't make another resource look like the connection cap.
	require.False(t, isRetryable(errw(&mysql.MySQLError{
		Number:  errNumUserLimitReached,
		Message: "User 'max_user_connections' has exceeded the 'max_questions' resource (current value: 1)",
	})))
	require.False(t, isRetryable(errw(&mysql.MySQLError{
		Number: errNumUserLimitReached,
		Message: "User 'x has exceeded the 'max_user_connections' resource' has exceeded the " +
			"'max_questions' resource (current value: 1)",
	})))
	require.False(t, isRetryable(errw(&mysql.MySQLError{Number: errNumTableNotExist})))
	require.False(t, isRetryable(&retriedError{error: errw(&mysql.MySQLError{Number: errNumConCount})}))
	require.False(t, isRetryable(nil))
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
		{"gb18030", []byte{0x61, 0x94, 0x39, 0xB7, 0x33, 0x62}, "a🍋b", true},
		{"ucs2", []byte{0x00, 0x61}, "a", true},
		{"ucs2", []byte{0xD8, 0x3C, 0xDF, 0x4B}, "", false},
		// MySQL maps A8BC to ḿ (U+1E3F); x/text doesn't, and writes U+FFFD,
		// which catalogMatch takes to match any character.
		{"gb18030", []byte{0xA8, 0xBC, 0x94, 0x39, 0xB7, 0x33}, "\uFFFD🍋", true},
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
		{"\uFFFD🍋", "ḿ?", true},
		{"\uFFFD", "", false},
		{"", "", true},
		{"日本", "日本", true},
		{"日本", "日木", false},
	}
	for _, tc := range testCases {
		require.Equal(t, tc.want, catalogMatch(tc.text, tc.catalog), "%q %q", tc.text, tc.catalog)
	}
}
