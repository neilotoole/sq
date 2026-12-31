package oracle

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/ast"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/loccorpus"
)

// TestProvider_DriverFor verifies the provider returns the Oracle driver for
// the Oracle type and rejects any other type.
func TestProvider_DriverFor(t *testing.T) {
	t.Parallel()
	p := &Provider{Log: slog.Default()}

	drvr, err := p.DriverFor(drivertype.Oracle)
	require.NoError(t, err)
	require.NotNil(t, drvr)

	_, err = p.DriverFor(drivertype.Pg)
	require.Error(t, err, "non-Oracle type must be rejected")
}

// TestDriveri_ValidateSource covers both the happy path and the type-mismatch
// rejection.
func TestDriveri_ValidateSource(t *testing.T) {
	t.Parallel()
	d := &driveri{log: slog.Default()}

	src := &source.Source{Handle: "@ora", Location: location.Parse(drivertype.Oracle, "")}
	got, err := d.ValidateSource(src)
	require.NoError(t, err)
	require.Same(t, src, got)

	_, err = d.ValidateSource(&source.Source{
		Handle: "@bad", Location: location.Parse(drivertype.Pg, ""),
	})
	require.Error(t, err, "wrong source type must be rejected")
}

// TestDriveri_DriverMetadata pins the static driver metadata.
func TestDriveri_DriverMetadata(t *testing.T) {
	t.Parallel()
	md := (&driveri{}).DriverMetadata()
	require.Equal(t, drivertype.Oracle, md.Type)
	require.True(t, md.IsSQL)
	require.False(t, md.IsEmbeddedSQL)
	require.Equal(t, 1521, md.DefaultPort)
	require.NotEmpty(t, md.Description)
}

// TestDriveri_Dialect pins the dialect configuration the renderer and batch
// machinery rely on.
func TestDriveri_Dialect(t *testing.T) {
	t.Parallel()
	dlct := (&driveri{}).Dialect()
	require.Equal(t, drivertype.Oracle, dlct.Type)
	require.False(t, dlct.Catalog, "Oracle uses schemas only")
	require.True(t, dlct.IntBool, "Oracle emulates BOOLEAN as NUMBER(1,0)")
	require.Equal(t, 1000, dlct.MaxBatchValues)
	require.NotNil(t, dlct.Placeholders)
	require.NotNil(t, dlct.Enquote)
}

// TestDriveri_ConnParams confirms the advertised go-ora connection parameters.
func TestDriveri_ConnParams(t *testing.T) {
	t.Parallel()
	params := (&driveri{}).ConnParams()
	require.Contains(t, params, "SSL")
	require.Contains(t, params, "wallet")
	require.Contains(t, params, "CONNECTION TIMEOUT")
	require.Contains(t, params, "SERVER LOCATION")
}

// TestConnParams_Classified checks that sq knows whether the value of each param
// that it suggests can be shown.
func TestConnParams_Classified(t *testing.T) {
	t.Parallel()
	for key := range (&driveri{}).ConnParams() {
		require.NotEqual(t, location.ParamUnlisted, location.ClassifyParam(drivertype.Oracle, key), key)
	}
}

// TestDriveri_LocationShape confirms the location grammar segments.
func TestDriveri_LocationShape(t *testing.T) {
	t.Parallel()
	shape := (&driveri{}).LocationShape()
	require.Equal(t, drivertype.Oracle, shape.Type)
	require.Equal(t, []string{"oracle"}, shape.Schemes)
	require.NotEmpty(t, shape.Segments)
}

// TestDriveri_ErrWrapFunc verifies the wrap func is wired and passes nil
// through unchanged.
func TestDriveri_ErrWrapFunc(t *testing.T) {
	t.Parallel()
	fn := (&driveri{}).ErrWrapFunc()
	require.NotNil(t, fn)
	require.NoError(t, fn(nil))
}

// TestEnquoteOracle verifies identifiers are double-quoted and upper-cased.
func TestEnquoteOracle(t *testing.T) {
	t.Parallel()
	require.Equal(t, `"ACTOR"`, enquoteOracle("actor"))
	require.Equal(t, `"ACTOR"`, enquoteOracle("Actor"))
	require.Equal(t, `"FIRST_NAME"`, enquoteOracle("first_name"))
}

// TestOracleSubstWherePlaceholders verifies "?" markers are rewritten to
// Oracle :N binds starting at the given offset, leaving other text intact.
func TestOracleSubstWherePlaceholders(t *testing.T) {
	t.Parallel()
	require.Equal(t, `"ID" = :3`, oracleSubstWherePlaceholders(`"ID" = ?`, 3))
	require.Equal(t,
		`"A" = :2 AND "B" = :3`,
		oracleSubstWherePlaceholders(`"A" = ? AND "B" = ?`, 2))
	require.Equal(t, `"ID" > 0`, oracleSubstWherePlaceholders(`"ID" > 0`, 1),
		"text without ? is unchanged")
}

// TestDriveri_Renderer verifies the renderer is assembled with the Oracle
// row-range, pre-render hook, and the function overrides/result-kind pins that
// keep computed NUMBER columns scanning correctly (issues #594, #839, #844).
func TestDriveri_Renderer(t *testing.T) {
	t.Parallel()
	r := (&driveri{}).Renderer()
	require.NotNil(t, r)
	require.NotNil(t, r.Range)
	require.NotEmpty(t, r.PreRender)

	require.Contains(t, r.FunctionOverrides, ast.FuncNameSchema)
	require.Contains(t, r.FunctionOverrides, ast.FuncNameCatalog)
	require.Contains(t, r.FunctionOverrides, ast.FuncNameAvg)
	require.Contains(t, r.FunctionOverrides, ast.FuncNameSum)

	require.Equal(t, kind.Int, r.FunctionResultKinds[ast.FuncNameCount])
	require.Equal(t, kind.Int, r.FunctionResultKinds[ast.FuncNameCountUnique])
	require.Equal(t, kind.Int, r.FunctionResultKinds[ast.FuncNameRowNum])
}

// TestDriveri_setScanType maps every kind to its expected scan type, including
// the Oracle-specific Bool→int64 mapping (NUMBER(1,0)).
func TestDriveri_setScanType(t *testing.T) {
	t.Parallel()
	d := &driveri{}
	testCases := []struct {
		knd  kind.Kind
		want any
	}{
		{kind.Null, sqlz.RTypeNullString},
		{kind.Text, sqlz.RTypeNullString},
		{kind.Unknown, sqlz.RTypeNullString},
		{kind.Int, sqlz.RTypeNullInt64},
		{kind.Float, sqlz.RTypeNullFloat64},
		{kind.Decimal, sqlz.RTypeNullDecimal},
		{kind.Bool, sqlz.RTypeNullInt64},
		{kind.Datetime, sqlz.RTypeNullTime},
		{kind.Date, sqlz.RTypeNullTime},
		{kind.Time, sqlz.RTypeNullTime},
		{kind.Bytes, sqlz.RTypeBytes},
	}
	for _, tc := range testCases {
		t.Run(tc.knd.String(), func(t *testing.T) {
			t.Parallel()
			ctd := &record.ColumnTypeData{}
			d.setScanType(ctd, tc.knd)
			require.Equal(t, tc.want, ctd.ScanType)
		})
	}
}

// TestDbTypeNameFromKind_Null covers the kind.Null branch not exercised by the
// internal test's main table.
func TestDbTypeNameFromKind_Null(t *testing.T) {
	t.Parallel()
	require.Equal(t, "VARCHAR2(4000)", dbTypeNameFromKind(kind.Null))
}

// TestKindFromDBTypeName_RemainingBranches covers the type names not exercised
// by TestKindFromDBTypeName, plus the unknown-type warning path (non-nil log).
func TestKindFromDBTypeName_RemainingBranches(t *testing.T) {
	t.Parallel()
	testCases := map[string]kind.Kind{
		"TIMETZ":         kind.Time,
		"ROWID":          kind.Text,
		"UROWID":         kind.Text,
		"VARCHAR":        kind.Text,
		"LONG":           kind.Text,
		"LONGVARCHAR":    kind.Text,
		"OCICLOBLOCATOR": kind.Text,
		"OCISTRING":      kind.Text,
		"OCIBLOBLOCATOR": kind.Bytes,
		"OCIFILELOCATOR": kind.Bytes,
		"VARRAW":         kind.Bytes,
		"LONGRAW":        kind.Bytes,
		"LONGVARRAW":     kind.Bytes,
		"OCIDATE":        kind.Datetime,
		"TIMESTAMPTZ":    kind.Datetime,
		"TIMESTAMPELTZ":  kind.Datetime,
		"BFLOAT":         kind.Float,
		"BDOUBLE":        kind.Float,
		"INTERVALYM":     kind.Text,
		"INTERVALDS":     kind.Text,
	}
	for dbTypeName, want := range testCases {
		t.Run(dbTypeName, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, want, kindFromDBTypeName(nil, "col", dbTypeName))
		})
	}

	// Unknown type with a non-nil logger exercises the log.Warn branch. Use a
	// discard logger so the warning doesn't print to stderr during the run.
	discard := slog.New(slog.DiscardHandler)
	require.Equal(t, kind.Unknown,
		kindFromDBTypeName(discard, "col", "SOME_UNKNOWN_TYPE"))
}

// TestDriveri_UnsupportedFeatures pins the error-returning stubs for features
// Oracle doesn't model the sq way (CREATE/DROP SCHEMA, and the
// not-yet-implemented AlterTableColumnKinds). None of these touch the DB, so a
// nil sqlz.DB is fine.
func TestDriveri_UnsupportedFeatures(t *testing.T) {
	t.Parallel()
	d := &driveri{}
	ctx := context.Background()

	require.Error(t, d.CreateSchema(ctx, nil, "x"))
	require.Error(t, d.DropSchema(ctx, nil, "x"))
	require.Error(t, d.AlterTableColumnKinds(ctx, nil, "t", nil, nil))
}

// TestDriveri_CatalogExists_Empty verifies that CatalogExists reports an empty
// catalog name as absent without querying the DB, so a nil sqlz.DB is fine.
func TestDriveri_CatalogExists_Empty(t *testing.T) {
	t.Parallel()
	d := &driveri{}

	exists, err := d.CatalogExists(context.Background(), nil, "")
	require.NoError(t, err)
	require.False(t, exists)
}

// Compile-time assertion mirroring the production var, kept local so the test
// file documents the contract it exercises.
var _ driver.SQLDriver = (*driveri)(nil)

// TestDriveri_MalformedLocation verifies that a location that isn't a valid URL
// is an error that doesn't show its password. The location is already resolved,
// so its password could be from a ${env:NAME} placeholder. The test doesn't
// connect: go-ora could read some of these as port 1521 of this computer.
func TestDriveri_MalformedLocation(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name       string
		loc        string
		wantReason string
	}{
		{"port", "oracle://alice:s3cret@127.0.0.1:x/sakila", "invalid port"},
		{"newline", "oracle://alice:s3cret@127.0.0.1:1521/sakila\n", "control character isn't allowed"},
		{"slash_in_password", "oracle://alice:s3cret/pa55@127.0.0.1/sakila", "invalid port"},
		{"no_host", "oracle://alice:s3cret", "invalid port"},
		{"bad_escape", "oracle://alice:%zzs3cret@127.0.0.1/sakila", "invalid percent-encoding"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := &source.Source{Handle: "@ora", Location: location.Parse(drivertype.Oracle, tc.loc)}
			_, _, err := connInput(src)
			require.ErrorContains(t, err, tc.wantReason)
			for _, s := range []string{"s3cret", "pa55", "%zz"} {
				require.NotContains(t, err.Error(), s)
			}
		})
	}
}

// TestConnInput_Errors checks the error for a location that the library can't parse, or that it would read
// with another host or port than it seems to have. It doesn't connect.
func TestConnInput_Errors(t *testing.T) {
	const prefix = "source @h: invalid oracle location"
	testCases := []loccorpus.ErrorCase{
		{Location: "oracle://a:12?hunter2@127.0.0.1:1/d", Want: prefix},
		{Location: "oracle://a:pw@h/d", Want: prefix + ": host has no port at byte 15"},
		{Location: "oracle://a:pw@:1/d", Want: prefix + ": empty connection servers"},
	}
	check := func(t *testing.T, _ context.Context, src *source.Source) error {
		t.Helper()
		_, _, err := connInput(src)
		return err
	}
	loccorpus.CheckErrors(t, drivertype.Oracle, testCases, check)
}
