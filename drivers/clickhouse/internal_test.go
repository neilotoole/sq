// Package clickhouse internal_test.go provides test exports and internal tests.
//
// This file serves two purposes:
//
//  1. Export Bridge: Provides exported aliases for unexported functions so that
//     external test packages (package clickhouse_test in *_test.go files) can
//     test internal functionality without being in the same package.
//
//  2. Internal Tests: Contains tests that need direct access to unexported
//     functions or types and are simpler to write in the same package.
//
// # Export Convention
//
// Unexported functions are exported with capitalized names:
//
//	dbTypeNameFromKind   -> DbTypeNameFromKind
//	buildCreateTableStmt -> BuildCreateTableStmt
//	kindFromClickHouseType -> KindFromClickHouseType
//
// This is a common Go testing pattern that maintains encapsulation while
// enabling thorough testing of internal behavior.
package clickhouse

import (
	"bytes"
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	clickhouse "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/source"
)

// Exported variables for testing unexported functions from external test packages.
// These allow tests in *_test.go files (package clickhouse_test) to access
// unexported functionality without modifying the public API.

// render.go exports.
var (
	DbTypeNameFromKind       = dbTypeNameFromKind
	BuildCreateTableStmt     = buildCreateTableStmt
	BuildCreateTableStmtName = buildCreateTableStmtName
	BuildUpdateStmt          = buildUpdateStmt
)

// metadata.go exports.
var (
	BaseTypeFromClickHouseType = baseTypeFromClickHouseType
	KindFromClickHouseType     = kindFromClickHouseType
	IsNullableType             = isNullableType
	IsNullableTypeUnwrapped    = isNullableTypeUnwrapped
	TableTypeFromEngine        = tableTypeFromEngine
	ConvertArrayToString       = convertArrayToString
	ResolveQualifiedColNames   = resolveQualifiedColNames
)

// wantConstraint holds the expected name and clause for a CHECK constraint.
type wantConstraint struct{ name, clause string }

// TestExtractClickHouseCheckConstraints tests the pure DDL parser used to
// extract CHECK constraints from system.tables.create_table_query.
func TestExtractClickHouseCheckConstraints(t *testing.T) {
	testCases := []struct {
		name     string
		ddl      string
		tblName  string
		wantLen  int
		wantCons []wantConstraint
	}{
		{
			name:    "no constraints",
			ddl:     "CREATE TABLE t (`id` Int64, `name` String) ENGINE = MergeTree ORDER BY id",
			tblName: "t",
			wantLen: 0,
		},
		{
			name: "single simple constraint",
			ddl: "CREATE TABLE t (`id` Int64, `price` Decimal(10, 2)," +
				" CONSTRAINT chk_price CHECK (price > 0)) ENGINE = MergeTree ORDER BY id",
			tblName: "t",
			wantLen: 1,
			wantCons: []wantConstraint{
				{"chk_price", "price > 0"},
			},
		},
		{
			name: "multiple constraints with nested parens",
			ddl: "CREATE TABLE t (`id` Int64, `age` Int32," +
				" CONSTRAINT chk_price CHECK (price > 0)," +
				" CONSTRAINT chk_age CHECK ((age >= 0) AND (age <= 150)))" +
				" ENGINE = MergeTree ORDER BY id",
			tblName: "t",
			wantLen: 2,
			wantCons: []wantConstraint{
				{"chk_price", "price > 0"},
				{"chk_age", "(age >= 0) AND (age <= 150)"},
			},
		},
		{
			name:    "empty DDL",
			ddl:     "",
			tblName: "t",
			wantLen: 0,
		},
		{
			// A closing paren inside a string literal must not close the CHECK
			// expression. Without string-literal awareness, balancedParenContents
			// exits at the ')' inside ')', truncating the clause to "name != '".
			name: "paren inside single-quoted string literal",
			ddl: "CREATE TABLE t (`id` Int64, `name` String," +
				" CONSTRAINT chk_name CHECK (name != ')')) ENGINE = MergeTree ORDER BY id",
			tblName: "t",
			wantLen: 1,
			wantCons: []wantConstraint{
				{"chk_name", "name != ')'"},
			},
		},
		{
			// Escaped quote (SQL-standard '' pair) inside a string that also
			// contains a closing paren must not prematurely end the expression.
			// Without '' awareness, balancedParenContents exits at the ')' inside
			// 'it''s)', truncating the clause to "name != 'it'".
			name:    "escaped quote and paren inside string literal",
			ddl:     "CREATE TABLE t (`id` Int64, CONSTRAINT chk_name CHECK (name != 'it''s)')) ENGINE = MergeTree ORDER BY id",
			tblName: "t",
			wantLen: 1,
			wantCons: []wantConstraint{
				{"chk_name", "name != 'it''s)'"},
			},
		},
		{
			// Backtick-quoted constraint name (space in name requires quoting).
			// H1: (\w+) would not match; broadened regex must capture the quoted
			// form and unquoteCHIdent must strip the backticks.
			name: "backtick-quoted constraint name",
			ddl: "CREATE TABLE t (`id` Int64, `age` Int32," +
				" CONSTRAINT `chk one` CHECK (age > 0)) ENGINE = MergeTree ORDER BY id",
			tblName: "t",
			wantLen: 1,
			wantCons: []wantConstraint{
				{"chk one", "age > 0"},
			},
		},
		{
			// Double-quoted constraint name. H1: must be captured and unquoted.
			name: "double-quoted constraint name",
			ddl: "CREATE TABLE t (`id` Int64, `price` Decimal(10, 2)," +
				` CONSTRAINT "chk_two" CHECK (price >= 0)) ENGINE = MergeTree ORDER BY id`,
			tblName: "t",
			wantLen: 1,
			wantCons: []wantConstraint{
				{"chk_two", "price >= 0"},
			},
		},
		{
			// Non-ASCII (Cyrillic) constraint name requires backtick quoting in
			// ClickHouse. H1: unquoted \w+ misses it; quoted form must be captured.
			name: "non-ASCII backtick-quoted constraint name",
			ddl: "CREATE TABLE t (`id` Int64, `qty` Int32," +
				" CONSTRAINT `проверка` CHECK (qty <> 0)) ENGINE = MergeTree ORDER BY id",
			tblName: "t",
			wantLen: 1,
			wantCons: []wantConstraint{
				{"проверка", "qty <> 0"},
			},
		},
		{
			// A closing paren inside a double-quoted identifier must not
			// prematurely close the CHECK expression. H2: balancedParenContents
			// lacked inDoubleQuote state; the ')' inside "weird)col" would drop
			// depth to 0, truncating the clause.
			name: "paren inside double-quoted identifier in clause",
			ddl: "CREATE TABLE t (`id` Int64," +
				` CONSTRAINT c CHECK ("weird)col" > 0)) ENGINE = MergeTree ORDER BY id`,
			tblName: "t",
			wantLen: 1,
			wantCons: []wantConstraint{
				{"c", `"weird)col" > 0`},
			},
		},
		{
			// Doubled double-quote in constraint name: "chk""two" encodes the name
			// chk"two. Fix B: the broadened checkConstraintRe must match through the
			// doubled inner quote; unquoteCHIdent then collapses "" -> ".
			// RED before fix B, GREEN after.
			name: "doubled double-quote in constraint name",
			ddl: "CREATE TABLE t (`id` Int64," +
				` CONSTRAINT "chk""two" CHECK (id > 0)) ENGINE = MergeTree ORDER BY id`,
			tblName: "t",
			wantLen: 1,
			wantCons: []wantConstraint{
				{`chk"two`, "id > 0"},
			},
		},
		{
			// Backslash-escaped double-quote inside a double-quoted identifier
			// followed by a closing paren: "a\")b" must not end the identifier at
			// the escaped ", so the ) inside is not counted as a depth change.
			// Fix C: without the backslash-skip in balancedParenContents, the
			// clause is truncated to "a\".
			// RED before fix C, GREEN after.
			name: "backslash-escaped quote inside double-quoted identifier",
			ddl: "CREATE TABLE t (`id` Int64," +
				" CONSTRAINT c CHECK (\"a\\\")b\" > 0)) ENGINE = MergeTree ORDER BY id",
			tblName: "t",
			wantLen: 1,
			wantCons: []wantConstraint{
				{"c", "\"a\\\")b\" > 0"},
			},
		},
		{
			// ClickHouse stores the CHECK expression as it formats it, without
			// parentheses of its own: on 26.3 and earlier even a
			// parenthesized declaration such as CHECK (price > 0) reads back as
			// below.
			name: "unparenthesized expression",
			ddl: "CREATE TABLE sakila.chk_t (`id` Int64, `price` Decimal(10, 2), CONSTRAINT chk_price_pos" +
				" CHECK price > 0) ENGINE = MergeTree ORDER BY id SETTINGS index_granularity = 8192",
			tblName: "chk_t",
			wantLen: 1,
			wantCons: []wantConstraint{
				{"chk_price_pos", "price > 0"},
			},
		},
		{
			// As 25.8 and 26.11 both report it. An expression that starts with
			// a parenthesis but doesn't end with its match is not a wrapped
			// one: the clause is the whole expression, not "age >= 0". One
			// that starts with a function call has no CHECK ( at all.
			name: "unparenthesized expressions, several",
			ddl: "CREATE TABLE sakila.chk_t (`id` Int64, `age` Int32, `name` String," +
				" CONSTRAINT chk_age CHECK (age >= 0) AND (age <= 150)," +
				" CONSTRAINT `chk name` CHECK name != ',)'," +
				" CONSTRAINT c3 CHECK length(name) < 10) ENGINE = MergeTree ORDER BY id" +
				" SETTINGS index_granularity = 8192",
			tblName: "chk_t",
			wantLen: 3,
			wantCons: []wantConstraint{
				{"chk_age", "(age >= 0) AND (age <= 150)"},
				{"chk name", "name != ',)'"},
				{"c3", "length(name) < 10"},
			},
		},
		{
			// A comma inside a function call's arguments doesn't end the
			// expression; only one at the column list's own level does.
			name: "comma inside function arguments",
			ddl: "CREATE TABLE t (`id` Int64, `name` String," +
				" CONSTRAINT c CHECK position(name, 'x') = 0, `other` Int32) ENGINE = MergeTree ORDER BY id",
			tblName: "t",
			wantLen: 1,
			wantCons: []wantConstraint{
				{"c", "position(name, 'x') = 0"},
			},
		},
		{
			// As 25.8 and 26.11 report it. A comma inside an array literal
			// doesn't end the expression.
			name: "comma inside array literal",
			ddl: "CREATE TABLE sakila.chk_arr (`id` Int64, `tags` Array(String)," +
				" CONSTRAINT c_arr CHECK tags != ['x', 'y'], CONSTRAINT c_next CHECK id > 0)" +
				" ENGINE = MergeTree ORDER BY id SETTINGS index_granularity = 8192",
			tblName: "chk_arr",
			wantLen: 2,
			wantCons: []wantConstraint{
				{"c_arr", "tags != ['x', 'y']"},
				{"c_next", "id > 0"},
			},
		},
		{
			// A comma inside a map literal doesn't end the expression either.
			name: "comma inside map literal",
			ddl: "CREATE TABLE t (`id` Int64, `m` Map(String, Int32)," +
				" CONSTRAINT c CHECK m != {'a': 1, 'b': 2}, `n` Int32) ENGINE = MergeTree ORDER BY id",
			tblName: "t",
			wantLen: 1,
			wantCons: []wantConstraint{
				{"c", "m != {'a': 1, 'b': 2}"},
			},
		},
		{
			// As 25.8 and 26.11 report it. Text in a comment that looks like a
			// constraint, with or without parentheses, isn't one.
			name: "constraint-like text in a column comment",
			ddl: "CREATE TABLE sakila.chk_cmt (`id` Int64 COMMENT 'CONSTRAINT fake CHECK id > 0'," +
				" `price` Int32 COMMENT 'CONSTRAINT fake2 CHECK (price > 0)'," +
				" CONSTRAINT real_chk CHECK price > 0) ENGINE = MergeTree ORDER BY id" +
				" SETTINGS index_granularity = 8192",
			tblName: "chk_cmt",
			wantLen: 1,
			wantCons: []wantConstraint{
				{"real_chk", "price > 0"},
			},
		},
		{
			// A quoted constraint name that looks like a header is still the
			// one constraint.
			name: "constraint-like quoted constraint name",
			ddl: "CREATE TABLE t (`id` Int64," +
				" CONSTRAINT `CONSTRAINT x CHECK y` CHECK id > 0) ENGINE = MergeTree ORDER BY id",
			tblName: "t",
			wantLen: 1,
			wantCons: []wantConstraint{
				{"CONSTRAINT x CHECK y", "id > 0"},
			},
		},
		{
			// Malformed DDL with no end to the expression: the name is still
			// surfaced, with an empty clause.
			name:    "unterminated expression",
			ddl:     "CREATE TABLE t (`id` Int64, CONSTRAINT c CHECK id > (0",
			tblName: "t",
			wantLen: 1,
			wantCons: []wantConstraint{
				{"c", ""},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractClickHouseCheckConstraints(tc.ddl, tc.tblName)
			require.Len(t, got, tc.wantLen)
			for i, want := range tc.wantCons {
				require.Equal(t, tc.tblName, got[i].Table)
				require.Equal(t, want.name, got[i].Name)
				require.Equal(t, want.clause, got[i].Clause)
			}
		})
	}
}

// TestExtractViewSelectFromCHDDL tests the pure-function DDL parser used to
// extract the SELECT text from a CREATE [MATERIALIZED] VIEW DDL string.
func TestExtractViewSelectFromCHDDL(t *testing.T) {
	testCases := []struct {
		name string
		ddl  string
		want string
	}{
		{
			// Standard view DDL: the common case.
			name: "standard view",
			ddl:  "CREATE VIEW sakila.actor_info AS SELECT id, name FROM actor",
			want: "SELECT id, name FROM actor",
		},
		{
			// Materialized view with TO target: " AS " appears once, before SELECT.
			name: "materialized view with TO target",
			ddl:  "CREATE MATERIALIZED VIEW sakila.mv TO sakila.mv_target AS SELECT id FROM actor",
			want: "SELECT id FROM actor",
		},
		{
			// " AS SELECT " match is preferred when the DDL has an earlier " AS "
			// (e.g. a column alias in the header), avoiding a false split.
			name: "AS SELECT preferred over earlier AS",
			ddl:  "CREATE VIEW db.v AS SELECT id AS alias_id FROM t",
			want: "SELECT id AS alias_id FROM t",
		},
		{
			// No " AS " in the DDL: must return "" rather than the raw DDL blob.
			// The old code returned the full string unchanged, which is wrong.
			name: "no AS returns empty string",
			ddl:  "CREATE TABLE t (id Int64) ENGINE = MergeTree ORDER BY id",
			want: "",
		},
		{
			// Empty input.
			name: "empty DDL",
			ddl:  "",
			want: "",
		},
		{
			// Lowercase keywords: case-insensitive matching.
			name: "lowercase as select",
			ddl:  "create view db.v as select id from t",
			want: "select id from t",
		},
		{
			// Non-ASCII runes before AS SELECT: the Unicode fi-ligature ﬁ
			// (U+FB01, 3 UTF-8 bytes) uppercases to "FI" (2 bytes), so two
			// occurrences create a 2-byte cumulative shift.  The old
			// strings.ToUpper+strings.Index approach applied the shifted index
			// to the original string, landing mid-word and returning
			// "S SELECT id FROM t" instead of "SELECT id FROM t".  The
			// regexp-based fix operates directly on the original bytes.
			name: "unicode byte-length-changing rune before AS SELECT",
			ddl:  "CREATE VIEW dbﬁﬁ.v AS SELECT id FROM t",
			want: "SELECT id FROM t",
		},
		{
			// Newline between AS and SELECT: the separator is matched
			// whitespace-flexibly, so a pretty-printed DDL is still parsed.
			// The old single-literal-space regex returned "" here.
			name: "newline between AS and SELECT",
			ddl:  "CREATE VIEW db.v AS\nSELECT id FROM t",
			want: "SELECT id FROM t",
		},
		{
			// Multiple spaces / tab around the separator.
			name: "multiple whitespace around AS SELECT",
			ddl:  "CREATE VIEW db.v AS  \tSELECT id FROM t",
			want: "SELECT id FROM t",
		},
		{
			// View body opening with a WITH (CTE) clause rather than SELECT:
			// "AS SELECT" does not match (the CTE's "AS (" and the trailing
			// SELECT are not adjacent), so the fallback returns the full body
			// from the first "AS" separator, preserving the WITH clause.
			name: "WITH-clause body via AS fallback",
			ddl:  "CREATE VIEW db.v AS WITH c AS (SELECT 1 AS n) SELECT n FROM c",
			want: "WITH c AS (SELECT 1 AS n) SELECT n FROM c",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractViewSelectFromCHDDL(tc.ddl)
			require.Equal(t, tc.want, got)
		})
	}
}

// clickhouse.go exports.
var LocationWithDefaultPort = locationWithDefaultPort

// errors.go exports.
var (
	HasErrCode             = hasErrCode
	IsErrUnknownTable      = isErrUnknownTable
	ErrCodeUnknownTable    = errCodeUnknownTable
	IsErrUnknownDatabase   = isErrUnknownDatabase
	ErrCodeUnknownDatabase = errCodeUnknownDatabase
)

// TestHasErrCode verifies that hasErrCode correctly identifies ClickHouse errors
// by their error code, even when the error has been wrapped by errw or other
// error wrappers.
//
// This is critical for error classification - sq needs to detect specific
// database errors (like "table not found") to provide appropriate responses.
// The test verifies:
//
//  1. Direct *clickhouse.Exception errors are recognized by code
//  2. Wrapped errors (via errw) still match by code using errors.As
func TestHasErrCode(t *testing.T) {
	// Create a ClickHouse exception with UNKNOWN_TABLE error code (60)
	var err error
	err = &clickhouse.Exception{
		Code:    60,
		Message: "Table sakila.does_not_exist doesn't exist. (UNKNOWN_TABLE)",
	}

	// Verify direct error detection
	require.True(t, hasErrCode(err, errCodeUnknownTable))

	// Verify wrapped error detection - errw wraps errors for stack traces
	// but hasErrCode should still find the underlying ClickHouse error
	err = errw(err)
	require.True(t, hasErrCode(err, errCodeUnknownTable))
}

// TestHasErrCode_UnknownDatabase verifies that hasErrCode correctly identifies
// ClickHouse UNKNOWN_DATABASE errors (code 81), even when wrapped.
func TestHasErrCode_UnknownDatabase(t *testing.T) {
	var err error
	err = &clickhouse.Exception{
		Code:    81,
		Message: "Database no_such_db does not exist. (UNKNOWN_DATABASE)",
	}

	// Verify direct error detection.
	require.True(t, hasErrCode(err, errCodeUnknownDatabase))
	require.True(t, isErrUnknownDatabase(err))
	require.False(t, isErrUnknownTable(err))

	// Verify wrapped error detection.
	err = errw(err)
	require.True(t, hasErrCode(err, errCodeUnknownDatabase))
	require.True(t, isErrUnknownDatabase(err))
}

func TestParseSemver(t *testing.T) {
	testCases := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "25.3.2.39", want: "v25.3.2"}, // four-part; regex caps at three
		{raw: "24.8.4.13", want: "v24.8.4"},
		{raw: "not-a-version", wantErr: true},
		{raw: "", wantErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := parseSemver(tc.raw)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// TestValidateSource_DoesNotLogPassword verifies that applying the default
// ClickHouse port does not emit the source location's inline password to the
// log. ValidateSource logs the before/after locations, and an inline password
// survives locationWithDefaultPort, so both values must be redacted.
//
// See CodeQL go/clear-text-logging alerts 992 and 993.
func TestValidateSource_DoesNotLogPassword(t *testing.T) {
	const passwd = "hunter2"

	buf := &bytes.Buffer{}
	d := &driveri{log: slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	}))}

	src := &source.Source{
		Handle:   "@ch",
		Type:     Type,
		Location: "clickhouse://alice:" + passwd + "@localhost/sakila",
	}

	got, err := d.ValidateSource(src)
	require.NoError(t, err)
	// Sanity check: the default port was applied, so the log call ran.
	require.Contains(t, got.Location, ":9000")
	require.NotContains(t, buf.String(), passwd, "password leaked to log")
}

// TestDoOpen_DoesNotLogPassword verifies that the connection-time
// default-port fallback in doOpen does not emit the source location's inline
// password to the log. This is the same leak as
// [TestValidateSource_DoesNotLogPassword], on the path taken by legacy sources
// stored before ValidateSource applied the default port.
func TestDoOpen_DoesNotLogPassword(t *testing.T) {
	const passwd = "hunter2"

	buf := &bytes.Buffer{}
	log := slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx := lg.NewContext(context.Background(), log)

	d := &driveri{log: log}
	src := &source.Source{
		Handle:   "@ch",
		Type:     Type,
		Location: "clickhouse://alice:" + passwd + "@localhost/sakila",
	}

	// sql.Open is lazy, so this does not contact a server.
	db, err := d.doOpen(ctx, src)
	if db != nil {
		t.Cleanup(func() { _ = db.Close() })
	}
	require.NoError(t, err)
	require.Contains(t, buf.String(), "Applied default ClickHouse port at connection time")
	require.NotContains(t, buf.String(), passwd, "password leaked to log")
}

// TestCompareBatchColumns verifies that a prepared batch whose columns differ
// from the insert columns, in name or order, is rejected. With no column list
// in the INSERT, the batch's columns are the table's at prepare time, so a
// concurrent ALTER could otherwise send values to the wrong columns.
func TestCompareBatchColumns(t *testing.T) {
	want := []string{`col\q`, "plain"}
	require.NoError(t, compareBatchColumns("t", []string{`col\q`, "plain"}, want))

	err := compareBatchColumns("t", []string{"plain", `col\q`}, want)
	require.Error(t, err)
	require.Contains(t, err.Error(), "don't match insert columns")

	require.Error(t, compareBatchColumns("t", []string{`col\q`}, want))
	require.Error(t, compareBatchColumns("t", []string{`col\q`, "plain", "extra"}, want))
}

// TestParenListBreak verifies which column lists parenListBreak accepts, and
// which name it blames for the others. The integration cases in cli's
// TestCmdSLQ_Insert_ClickHouseEscapedColumnNames check the same names against
// clickhouse-go. See #1501.
func TestParenListBreak(t *testing.T) {
	testCases := []struct {
		name string
		cols []string
		want int
	}{
		{name: "plain", cols: []string{"a", "b"}, want: -1},
		{name: "balanced", cols: []string{"count(x)", "plain"}, want: -1},
		{name: "whole_name", cols: []string{"(x)"}, want: -1},
		{name: "two_groups", cols: []string{"f(a)(b)"}, want: -1},
		{name: "empty_parens", cols: []string{"f()"}, want: -1},
		{name: "space_inside", cols: []string{"f( x)"}, want: -1},
		{name: "pair_across_names", cols: []string{"open(", "close)", "plain"}, want: -1},
		{name: "pair_across_three", cols: []string{"a(", "b", "c)"}, want: -1},
		{name: "close_only", cols: []string{"plain", "col)q"}, want: 1},
		{name: "open_only", cols: []string{"col(q", "plain"}, want: 0},
		{name: "open_last", cols: []string{"plain", "col(q"}, want: 1},
		{name: "reversed_pair", cols: []string{"close)", "open("}, want: 0},
		{name: "nested", cols: []string{"plain", "f((x))"}, want: 1},
		{name: "nested_across_names", cols: []string{"a(", "b(", "c))"}, want: 1},
		{name: "space_before", cols: []string{"f (x)"}, want: 0},
		{name: "tab_before", cols: []string{"f\t(x)"}, want: 0},
		{name: "newline_before", cols: []string{"f\n(x)"}, want: 0},
		// Go's regexp \s doesn't match a vertical tab, so clickhouse-go
		// doesn't take "\v(" for the start of the list.
		{name: "vtab_before", cols: []string{"f\v(x)"}, want: -1},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			quoted := make([]string, len(tc.cols))
			for i, col := range tc.cols {
				quoted[i] = enquoteClickHouse(col)
			}
			require.Equal(t, tc.want, parenListBreak(quoted))
		})
	}
}

// TestGetTablesMetadata_MaxOpenOne verifies that getTablesMetadata does not
// hang when the connection pool is limited to a single open connection.
// Previously, it called getColumnsMetadata inside the system.tables rows loop,
// which required a second connection while the outer rows were still open.
// See #1758.
func TestGetTablesMetadata_MaxOpenOne(t *testing.T) {
	t.Parallel()

	db := sql.OpenDB(singleConnMetaConnector{})
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tables, err := getTablesMetadata(ctx, db, "sakila")
	require.NoError(t, err)
	require.Len(t, tables, 2)

	require.Equal(t, "actor", tables[0].Name)
	require.Equal(t, "sakila.actor", tables[0].FQName)
	require.Equal(t, sqlz.TableTypeTable, tables[0].TableType)
	require.Equal(t, int64(2), tables[0].RowCount)
	require.NotNil(t, tables[0].Size)
	require.Equal(t, int64(1024), *tables[0].Size)
	require.Len(t, tables[0].Columns, 2)
	require.Equal(t, "actor_id", tables[0].Columns[0].Name)
	require.Equal(t, kind.Int, tables[0].Columns[0].Kind)
	require.Equal(t, "first_name", tables[0].Columns[1].Name)
	require.Equal(t, kind.Text, tables[0].Columns[1].Kind)
	require.NotNil(t, tables[0].Layout)
	require.Len(t, tables[0].Layout.SortOrder, 1)
	require.Equal(t, "actor_id", tables[0].Layout.SortOrder[0].Column)

	require.Equal(t, "actor_view", tables[1].Name)
	require.Equal(t, sqlz.TableTypeView, tables[1].TableType)
	require.Nil(t, tables[1].Size)
	require.Len(t, tables[1].Columns, 1)
	require.Equal(t, "actor_id", tables[1].Columns[0].Name)
	require.Nil(t, tables[1].Layout)

	emptyTables, err := getTablesMetadata(ctx, db, "empty")
	require.NoError(t, err)
	require.Nil(t, emptyTables)
}

type singleConnMetaConnector struct{}

func (singleConnMetaConnector) Connect(context.Context) (sqldriver.Conn, error) {
	return singleConnMetaConn{}, nil
}

func (singleConnMetaConnector) Driver() sqldriver.Driver {
	return singleConnMetaDriver{}
}

type singleConnMetaDriver struct{}

func (singleConnMetaDriver) Open(string) (sqldriver.Conn, error) {
	return singleConnMetaConn{}, nil
}

type singleConnMetaConn struct{}

func (singleConnMetaConn) Prepare(string) (sqldriver.Stmt, error) {
	return nil, sqldriver.ErrSkip
}

func (singleConnMetaConn) Close() error { return nil }

func (singleConnMetaConn) Begin() (sqldriver.Tx, error) {
	return nil, sqldriver.ErrSkip
}

func (singleConnMetaConn) QueryContext(
	_ context.Context, query string, args []sqldriver.NamedValue,
) (sqldriver.Rows, error) {
	if strings.Contains(query, "FROM system.tables") {
		cols := []string{"name", "engine", "total_rows", "total_bytes", "sorting_key", "partition_key", "engine_full"}
		if dbName, _ := args[0].Value.(string); dbName == "empty" {
			return &sliceRows{cols: cols}, nil
		}
		return &sliceRows{
			cols: cols,
			data: [][]sqldriver.Value{
				{"actor", "MergeTree", int64(2), int64(1024), "actor_id", "", "MergeTree ORDER BY actor_id"},
				{"actor_view", "View", nil, nil, "", "", "View"},
			},
		}, nil
	}
	if strings.Contains(query, "FROM system.columns") {
		tblName, _ := args[1].Value.(string)
		switch tblName {
		case "actor":
			return &sliceRows{
				cols: []string{"name", "type", "position", "default_kind", "default_expression", "comment"},
				data: [][]sqldriver.Value{
					{"actor_id", "Int64", int64(1), "", "", ""},
					{"first_name", "String", int64(2), "", "", ""},
				},
			}, nil
		case "actor_view":
			return &sliceRows{
				cols: []string{"name", "type", "position", "default_kind", "default_expression", "comment"},
				data: [][]sqldriver.Value{
					{"actor_id", "Int64", int64(1), "", "", ""},
				},
			}, nil
		}
	}
	return &sliceRows{}, nil
}

type sliceRows struct {
	cols []string
	data [][]sqldriver.Value
	idx  int
}

func (r *sliceRows) Columns() []string { return r.cols }
func (r *sliceRows) Close() error      { return nil }

func (r *sliceRows) Next(dest []sqldriver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}
