package sqlserver

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"testing"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh/loccorpus"
)

func TestDoOpen_CatalogLogRedactsLiteralPassword(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx := lg.NewContext(t.Context(), log)
	src := &source.Source{
		Location: location.ParseLiteral(drivertype.None, "sqlserver://sa@localhost?password=${env:SYNTHETIC_MSSQL_PASSWORD}"),
		Catalog:  "reports",
	}

	drvr := &driveri{log: log}
	db, err := drvr.doOpen(ctx, src)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	require.NotContains(t, logs.String(), "SYNTHETIC_MSSQL_PASSWORD")
	require.Contains(t, logs.String(), `conn="sqlserver://sa:xxxxx@localhost?database=reports&`)
}

func Test_setTypeFields(t *testing.T) {
	valid := func(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: true} }
	str := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
	p := func(v int64) *int64 { return &v }

	testCases := []struct {
		name           string
		meta           columnMeta
		wantBaseType   string
		wantColumnType string
		wantParams     *sqlz.TypeParams
	}{
		{
			name: "varchar", meta: columnMeta{DataType: "varchar", CharMaxLength: valid(16)},
			wantBaseType: "varchar", wantColumnType: "varchar(16)", wantParams: &sqlz.TypeParams{Length: p(16)},
		},
		{
			name: "nvarchar_max", meta: columnMeta{DataType: "nvarchar", CharMaxLength: valid(-1)},
			wantBaseType: "nvarchar", wantColumnType: "nvarchar(max)", wantParams: &sqlz.TypeParams{LengthMax: true},
		},
		{
			name: "varbinary_max", meta: columnMeta{DataType: "varbinary", CharMaxLength: valid(-1)},
			wantBaseType: "varbinary", wantColumnType: "varbinary(max)", wantParams: &sqlz.TypeParams{LengthMax: true},
		},
		{
			name: "nchar", meta: columnMeta{DataType: "nchar", CharMaxLength: valid(4)},
			wantBaseType: "nchar", wantColumnType: "nchar(4)", wantParams: &sqlz.TypeParams{Length: p(4)},
		},
		{
			name: "binary", meta: columnMeta{DataType: "binary", CharMaxLength: valid(3)},
			wantBaseType: "binary", wantColumnType: "binary(3)", wantParams: &sqlz.TypeParams{Length: p(3)},
		},
		{
			name: "decimal", meta: columnMeta{DataType: "decimal", NumericPrecision: valid(10), NumericScale: valid(2)},
			wantBaseType: "decimal", wantColumnType: "decimal(10,2)",
			wantParams: &sqlz.TypeParams{Precision: p(10), Scale: p(2)},
		},
		{
			// A scale of 0 is a value, and is reported.
			name: "numeric_scale_0", meta: columnMeta{DataType: "numeric", NumericPrecision: valid(5), NumericScale: valid(0)},
			wantBaseType: "numeric", wantColumnType: "numeric(5,0)",
			wantParams: &sqlz.TypeParams{Precision: p(5), Scale: p(0)},
		},
		{
			name: "datetime2", meta: columnMeta{DataType: "datetime2", DateTimePrecision: valid(3)},
			wantBaseType: "datetime2", wantColumnType: "datetime2(3)",
			wantParams: &sqlz.TypeParams{DatetimePrecision: p(3)},
		},
		{
			// A precision of 0 is a value too.
			name: "time_0", meta: columnMeta{DataType: "time", DateTimePrecision: valid(0)},
			wantBaseType: "time", wantColumnType: "time(0)", wantParams: &sqlz.TypeParams{DatetimePrecision: p(0)},
		},
		{
			name: "datetimeoffset", meta: columnMeta{DataType: "datetimeoffset", DateTimePrecision: valid(7)},
			wantBaseType: "datetimeoffset", wantColumnType: "datetimeoffset(7)",
			wantParams: &sqlz.TypeParams{DatetimePrecision: p(7)},
		},

		{
			// Not expected from the catalog, but a missing parameter is left
			// out rather than invented.
			name: "decimal_no_scale", meta: columnMeta{DataType: "decimal", NumericPrecision: valid(10)},
			wantBaseType: "decimal", wantColumnType: "decimal",
		},
		{
			// An empty DOMAIN_NAME is no alias.
			name: "empty_domain", meta: columnMeta{DataType: "int", DomainSchema: str(""), DomainName: str("")},
			wantBaseType: "int", wantColumnType: "int",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			col := &metadata.Column{}
			setTypeFields(col, tc.meta)
			require.Equal(t, tc.wantBaseType, col.BaseType)
			require.Equal(t, tc.wantColumnType, col.ColumnType)
			require.Equal(t, tc.wantParams, col.TypeParams)
			require.Empty(t, col.TypeSchema)
			require.Nil(t, col.UnderlyingType)
		})
	}
}

// Test_setTypeFields_noParams checks types whose precision or length is
// fixed by the type: the catalog reports a value, but the type takes no
// parameter, so base_type and column_type are the bare name.
func Test_setTypeFields_noParams(t *testing.T) {
	valid := func(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: true} }
	testCases := []columnMeta{
		{DataType: "float", NumericPrecision: valid(53)},
		{DataType: "real", NumericPrecision: valid(24)},
		{DataType: "int", NumericPrecision: valid(10)},
		{DataType: "money", NumericPrecision: valid(19), NumericScale: valid(4)},
		{DataType: "date", DateTimePrecision: valid(0)},
		{DataType: "datetime", DateTimePrecision: valid(3)},
		{DataType: "text", CharMaxLength: valid(2147483647)},
		{DataType: "xml", CharMaxLength: valid(-1)},
		{DataType: "hierarchyid", CharMaxLength: valid(892)},
	}
	for _, meta := range testCases {
		t.Run(meta.DataType, func(t *testing.T) {
			col := &metadata.Column{}
			setTypeFields(col, meta)
			require.Equal(t, meta.DataType, col.BaseType)
			require.Equal(t, meta.DataType, col.ColumnType)
			require.Nil(t, col.TypeParams)
		})
	}
}

func Test_setTypeFields_alias(t *testing.T) {
	valid := func(v int64) sql.NullInt64 { return sql.NullInt64{Int64: v, Valid: true} }
	str := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }

	col := &metadata.Column{}
	setTypeFields(col, columnMeta{
		DataType: "varchar", CharMaxLength: valid(11), DomainSchema: str("dbo"), DomainName: str("ssn"),
	})
	require.Equal(t, "ssn", col.BaseType)
	require.Equal(t, "dbo", col.TypeSchema)
	require.Equal(t, "dbo.ssn", col.ColumnType)
	require.Nil(t, col.TypeParams)
	l := int64(11)
	require.Equal(t, &sqlz.TypeInfo{
		BaseType: "varchar", ColumnType: "varchar(11)", TypeParams: &sqlz.TypeParams{Length: &l},
	}, col.UnderlyingType)

	// The schema and name are quoted where SQL Server requires it.
	col = &metadata.Column{}
	setTypeFields(col, columnMeta{DataType: "int", DomainSchema: str("my schema"), DomainName: str("user")})
	require.Equal(t, "user", col.BaseType)
	require.Equal(t, "my schema", col.TypeSchema, "type_schema is raw")
	require.Equal(t, "[my schema].[user]", col.ColumnType)
	require.Equal(t, &sqlz.TypeInfo{BaseType: "int", ColumnType: "int"}, col.UnderlyingType)
}

func Test_quoteIdentIfNeeded(t *testing.T) {
	testCases := map[string]string{
		"dbo":      "dbo",
		"ssn":      "ssn",
		"_x1":      "_x1",
		"a$b#c@d":  "a$b#c@d",
		"Ünïcode":  "Ünïcode",
		"user":     "[user]",
		"Order":    "[Order]",
		"my type":  "[my type]",
		"1abc":     "[1abc]",
		"#temp":    "[#temp]",
		"@var":     "[@var]",
		"a]b":      "[a]]b]",
		"a-b":      "[a-b]",
		"":         "[]",
		"type":     "type",
		"sakila_x": "sakila_x",
	}
	for in, want := range testCases {
		t.Run(in, func(t *testing.T) {
			require.Equal(t, want, quoteIdentIfNeeded(in))
		})
	}
}

func Test_placeholders(t *testing.T) {
	testCases := []struct {
		numCols int
		numRows int
		want    string
	}{
		{numCols: 0, numRows: 0, want: ""},
		{numCols: 1, numRows: 1, want: "(@p1)"},
		{numCols: 2, numRows: 1, want: "(@p1, @p2)"},
		{numCols: 1, numRows: 2, want: "(@p1), (@p2)"},
		{numCols: 2, numRows: 2, want: "(@p1, @p2), (@p3, @p4)"},
	}

	for _, tc := range testCases {
		got := placeholders(tc.numCols, tc.numRows)
		require.Equal(t, tc.want, got)
	}
}

func Test_hasErrCode(t *testing.T) {
	const wantCode = 100
	var err error

	require.False(t, hasErrCode(nil, wantCode))
	err = errors.New("huzzah")
	require.False(t, hasErrCode(err, wantCode))

	err = mssql.Error{
		Number: wantCode,
	}

	require.True(t, hasErrCode(err, wantCode))
}

// Test_isObjectVanishedErr pins the predicate that a source-wide metadata scan
// uses to tolerate objects dropped mid-scan by concurrent DDL: error 15009
// (sp_spaceused, object does not exist), error 208 (invalid object name, e.g.
// from the view row-count fallback), and error 4413 (view binding errors,
// when a view's underlying object vanished). In production the errors arrive
// wrapped via errw (which maps 208 to driver.NotExistError), so wrapped forms
// are covered too. See issue #1027.
func Test_isObjectVanishedErr(t *testing.T) {
	testCases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "object_not_exist_15009", err: mssql.Error{Number: errCodeObjectNotExist}, want: true},
		{name: "object_not_exist_15009_wrapped", err: errw(mssql.Error{Number: errCodeObjectNotExist}), want: true},
		{name: "bad_object_208", err: mssql.Error{Number: errCodeBadObject}, want: true},
		{name: "bad_object_208_wrapped", err: errw(mssql.Error{Number: errCodeBadObject}), want: true},
		{name: "view_binding_4413", err: mssql.Error{Number: errCodeViewBindingErr}, want: true},
		{name: "view_binding_4413_wrapped", err: errw(mssql.Error{Number: errCodeViewBindingErr}), want: true},
		{
			name: "not_exist_error",
			err:  driver.NewNotExistError(errors.New("table {t} not found"), "t"),
			want: true,
		},
		{name: "identity_insert_544", err: mssql.Error{Number: errCodeIdentityInsert}, want: false},
		{name: "wrapped_other_code", err: errw(mssql.Error{Number: errCodeIdentityInsert}), want: false},
		{name: "non_mssql_error", err: errors.New("huzzah"), want: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, isObjectVanishedErr(tc.err))
		})
	}
}

// Test_isErrDeadlockVictim pins the retry predicate for catalog metadata
// queries chosen as a deadlock victim (error 1205) by concurrent DDL. See
// issue #1031.
func Test_isErrDeadlockVictim(t *testing.T) {
	require.False(t, isErrDeadlockVictim(nil))
	require.False(t, isErrDeadlockVictim(errors.New("huzzah")))
	require.False(t, isErrDeadlockVictim(mssql.Error{Number: errCodeBadObject}))
	require.True(t, isErrDeadlockVictim(mssql.Error{Number: errCodeDeadlockVictim}))
	require.True(t, isErrDeadlockVictim(errw(mssql.Error{Number: errCodeDeadlockVictim})))
}

func TestParseSemver(t *testing.T) {
	testCases := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "16.0.4115.5", want: "v16.0.4115"}, // four-part; regex caps at three
		{raw: "15.0.2000.5", want: "v15.0.2000"},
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

// Test_buildUpdateStmt verifies that only the placeholders of the WHERE clause
// are replaced, and not a question mark in a name.
func Test_buildUpdateStmt(t *testing.T) {
	got, err := buildUpdateStmt(tablefq.T{Schema: "s?", Table: "t?"}, []string{"a?", "b"}, "c = ? AND d = ?")
	require.NoError(t, err)
	require.Equal(t, `UPDATE "s?"."t?" SET "a?" = @p1, "b" = @p2 WHERE c = @p3 AND d = @p4`, got)

	got, err = buildUpdateStmt(tablefq.New("t"), []string{"a"}, "")
	require.NoError(t, err)
	require.Equal(t, `UPDATE "t" SET "a" = @p1`, got)

	_, err = buildUpdateStmt(tablefq.New("t"), nil, "")
	require.Error(t, err)
}

// TestConnInput_Errors checks the error for a location that the library can't parse, or that it would read
// with another host or port than it seems to have. It doesn't connect.
func TestConnInput_Errors(t *testing.T) {
	const prefix = "source @h: invalid sqlserver location"
	testCases := []loccorpus.ErrorCase{
		{Location: "sqlserver://a:hunter2/x", Want: prefix + ": invalid port at byte 15"},
		{Location: "server=h,hunter2", Want: prefix + ": invalid param {server}"},
	}
	check := func(t *testing.T, ctx context.Context, src *source.Source) error {
		t.Helper()
		_, _, err := connInput(ctx, src)
		return err
	}
	loccorpus.CheckErrors(t, drivertype.MSSQL, testCases, check)
}
