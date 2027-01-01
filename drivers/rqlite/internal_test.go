package rqlite

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"net"
	"slices"
	"testing"

	_ "github.com/mattn/go-sqlite3" // For TestWriteAtomic_DBTypeCheck.
	"github.com/rqlite/gorqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh/tu"
)

// Exported for external_test consumers in drivers/rqlite/*_test.go.
var (
	KindFromDBTypeName = kindFromDBTypeName
	RTypeNullTime      = rtypeNullTime
	ContainsDML        = containsDML
)

// GetTblRowCounts returns the results of getTblRowCounts, with -1 for a table that
// doesn't exist. Exported for external_test consumers.
func GetTblRowCounts(ctx context.Context, db sqlz.DB, names []string) ([]int64, error) {
	results, err := getTblRowCounts(ctx, db, names)
	if err != nil {
		return nil, err
	}
	counts := make([]int64, len(results))
	for i, result := range results {
		switch {
		case result.err == nil:
			counts[i] = result.val
		case errz.Has[*driver.NotExistError](result.err):
			counts[i] = -1
		default:
			return nil, result.err
		}
	}
	return counts, nil
}

// SQLTokens returns the tokens sqlTokens yields for text. Exported for
// external_test consumers.
func SQLTokens(text string) []string {
	return slices.Collect(sqlTokens(text))
}

// NoRowsResult is noRowsResult, exported for external_test consumers.
type NoRowsResult = noRowsResult

// ExecNonTx executes query as a single non-transactional request via
// writeNonTx. Exported for external_test consumers that need to toggle
// connection-level pragmas such as foreign_keys, which are no-ops when
// executed through the regular transaction-wrapped write path (gh776).
func ExecNonTx(ctx context.Context, db sqlz.DB, query string) error {
	_, err := writeNonTx(ctx, db, gorqlite.ParameterizedStatement{Query: query})
	return err
}

func TestPlaceholders(t *testing.T) {
	testCases := []struct {
		numCols int
		numRows int
		want    string
	}{
		{numCols: 0, numRows: 0, want: ""},
		{numCols: 1, numRows: 1, want: "(?)"},
		{numCols: 2, numRows: 1, want: "(?, ?)"},
		{numCols: 1, numRows: 2, want: "(?), (?)"},
		{numCols: 2, numRows: 2, want: "(?, ?), (?, ?)"},
	}

	for _, tc := range testCases {
		got := placeholders(tc.numCols, tc.numRows)
		require.Equal(t, tc.want, got)
	}
}

func TestDsnFromLocation(t *testing.T) {
	testCases := []struct {
		loc     string
		want    string
		wantErr bool
	}{
		{loc: "", wantErr: true},
		{loc: "sqlite3://foo.db", wantErr: true},
		{loc: "http://host:4001", wantErr: true},
		{loc: Prefix + "host:4001", want: "http://host:4001"},
		{loc: Prefix + "user:pass@host:4001", want: "http://user:pass@host:4001"},
		{loc: Prefix + "host:4001?level=strong", want: "http://host:4001?level=strong"},
		{loc: Prefix + "host:4001?tls=true", want: "https://host:4001"},
		{loc: Prefix + "user:pass@host:4001?tls=true&level=none", want: "https://user:pass@host:4001?level=none"},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			got, _, err := dsnFromLocation(tc.loc)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestDBTypeForKind(t *testing.T) {
	testCases := map[kind.Kind]string{
		kind.Text:     "TEXT",
		kind.Int:      "INTEGER",
		kind.Float:    "REAL",
		kind.Bytes:    "BLOB",
		kind.Decimal:  "NUMERIC",
		kind.Bool:     "BOOLEAN",
		kind.Datetime: "DATETIME",
		kind.Date:     "DATE",
		kind.Time:     "TIME",
		kind.UUID:     "UUID TEXT",
		kind.Unknown:  "TEXT",
		kind.Null:     "TEXT",
	}

	for knd, want := range testCases {
		t.Run(knd.String(), func(t *testing.T) {
			require.Equal(t, want, DBTypeForKind(knd))
		})
	}
}

func TestKindFromDBTypeName(t *testing.T) {
	ctx := context.Background()
	// The kind mapping mirrors SQLite affinity rules. These cases cover
	// the common direct matches, the parameterized-suffix stripping, and
	// the fallback affinity branches.
	testCases := map[string]kind.Kind{
		"INTEGER":        kind.Int,
		"BIGINT":         kind.Int,
		"TEXT":           kind.Text,
		"VARCHAR(45)":    kind.Text,
		"BLOB":           kind.Bytes,
		"DATETIME":       kind.Datetime,
		"TIMESTAMP":      kind.Datetime,
		"DATE":           kind.Date,
		"TIME":           kind.Time,
		"BOOLEAN":        kind.Bool,
		"NUMERIC":        kind.Decimal,
		"DECIMAL":        kind.Decimal,
		"REAL":           kind.Float,
		"FLOAT":          kind.Float,
		"INT2":           kind.Int,
		"MEDIUMINT":      kind.Int,
		"NCHAR":          kind.Text,
		"DOUBLE":         kind.Float,
		"someInteger":    kind.Int,  // affinity rule: contains "INT"
		"someText":       kind.Text, // affinity rule: contains "TEXT"
		"longCLOB":       kind.Text, // affinity rule: contains "CLOB"
		"weirdBLOBish":   kind.Bytes,
		"UUID":           kind.UUID,
		"uuid":           kind.UUID,
		"UUID TEXT":      kind.UUID,
		"uuid text":      kind.UUID,
		"UUID  TEXT":     kind.UUID,
		"UUID\nTEXT":     kind.UUID,
		"DECIMAL (10,2)": kind.Decimal,
		"DATETIME (6)":   kind.Datetime,
	}
	for dbType, want := range testCases {
		t.Run(dbType, func(t *testing.T) {
			require.Equal(t, want, kindFromDBTypeName(ctx, "col", dbType, nil))
		})
	}
}

func TestBuildCreateTableStmt(t *testing.T) {
	tblDef := &schema.Table{
		Name:          "actor",
		PKColName:     "actor_id",
		AutoIncrement: true,
		Cols: []*schema.Column{
			{Name: "actor_id", Kind: kind.Int, NotNull: true},
			{Name: "first_name", Kind: kind.Text, NotNull: true, HasDefault: true},
			{Name: "last_name", Kind: kind.Text},
			{Name: "last_update", Kind: kind.Datetime, NotNull: true, HasDefault: true},
		},
	}

	got := buildCreateTableStmt(tablefq.New(tblDef.Name), tblDef)

	require.Contains(t, got, `CREATE TABLE "actor"`)
	require.Contains(t, got, `"actor_id" INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL`)
	require.Contains(t, got, `"first_name" TEXT DEFAULT '' NOT NULL`)
	require.Contains(t, got, `"last_name" TEXT`)
	require.Contains(t, got, `"last_update" DATETIME DEFAULT '1970-01-01T00:00:00' NOT NULL`)
}

func TestBuildUpdateStmt(t *testing.T) {
	t.Run("with where", func(t *testing.T) {
		got, err := buildUpdateStmt(tablefq.New("actor"), []string{"first_name", "last_name"}, "actor_id = ?")
		require.NoError(t, err)
		require.Equal(t, `UPDATE "actor" SET "first_name" = ?, "last_name" = ? WHERE actor_id = ?`, got)
	})
	t.Run("no where", func(t *testing.T) {
		got, err := buildUpdateStmt(tablefq.New("actor"), []string{"first_name"}, "")
		require.NoError(t, err)
		require.Equal(t, `UPDATE "actor" SET "first_name" = ?`, got)
	})
	t.Run("no cols errors", func(t *testing.T) {
		_, err := buildUpdateStmt(tablefq.New("actor"), nil, "")
		require.ErrorContains(t, err, "no columns")
	})
}

func TestWriteAtomic_DBTypeCheck(t *testing.T) {
	ctx := context.Background()

	// Open an in-memory sqlite3 db just to obtain a real *sql.Tx for the
	// type-switch check. No network involved.
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	t.Run("rejects *sql.Tx", func(t *testing.T) {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = tx.Rollback() })

		_, err = writeAtomic(ctx, tx)
		require.Error(t, err)
		require.Contains(t, err.Error(), "*sql.Tx")
	})
}

func TestLocationWithDefaultPort(t *testing.T) {
	testCases := []struct {
		loc       string
		wantLoc   string
		wantAdded bool
		wantErr   bool
	}{
		{loc: "", wantErr: true},
		{loc: "://bad", wantErr: true},
		{loc: "rqlite://host:4001", wantLoc: "rqlite://host:4001", wantAdded: false},
		{loc: "rqlite://host", wantLoc: "rqlite://host:4001", wantAdded: true},
		{loc: "rqlite://user:pass@host", wantLoc: "rqlite://user:pass@host:4001", wantAdded: true},
		{loc: "rqlite://host:9999", wantLoc: "rqlite://host:9999", wantAdded: false},
		{loc: "rqlite://host?level=strong", wantLoc: "rqlite://host:4001?level=strong", wantAdded: true},
		{loc: "rqlite://[::1]", wantLoc: "rqlite://[::1]:4001", wantAdded: true},
		{loc: "rqlite://[::1]:5000", wantLoc: "rqlite://[::1]:5000", wantAdded: false},
		{loc: "rqlite://user@[::1]", wantLoc: "rqlite://user@[::1]:4001", wantAdded: true},
	}

	for _, tc := range testCases {
		t.Run(tu.Name(tc.loc), func(t *testing.T) {
			got, added, err := locationWithDefaultPort(tc.loc)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantLoc, got)
			require.Equal(t, tc.wantAdded, added)
		})
	}
}

// TestLocationWithDefaultPort_RedactsCreds verifies that a malformed
// location whose url.Parse fails does not echo inline credentials: the
// *url.Error from url.Parse embeds the raw location (password included),
// so the error path must strip it.
func TestLocationWithDefaultPort_RedactsCreds(t *testing.T) {
	_, _, err := locationWithDefaultPort("rqlite://user:s3cret@\x7fbad-host:4001")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "s3cret")
}

// TestCoerceFloat64 covers the per-kind reshaping that
// newRecordFromScanRow applies to gorqlite's JSON-number float64
// returns. The Sakila-driven cross-driver tests exercise the kind.Int
// branch end-to-end, but they would still pass if the upstream Sakila
// image switched actor_id from NUMERIC to INTEGER. This table-driven
// case keeps direct coverage on the helper regardless of the upstream
// schema choice.
func TestCoerceFloat64(t *testing.T) {
	mkMeta := func(k kind.Kind) record.Meta {
		return record.Meta{record.NewFieldMeta(&record.ColumnTypeData{Name: "c", Kind: k}, "c")}
	}

	testCases := []struct {
		name string
		knd  kind.Kind
		in   float64
		want any
	}{
		{name: "int_whole", knd: kind.Int, in: 42, want: int64(42)},
		{name: "int_truncates_fraction", knd: kind.Int, in: 42.9, want: int64(42)},
		{name: "decimal_integer_preserved", knd: kind.Decimal, in: 42, want: decimal.NewFromInt(42)},
		{name: "decimal_fractional_preserved", knd: kind.Decimal, in: 19.99, want: decimal.NewFromFloat(19.99)},
		{name: "bool_zero_false", knd: kind.Bool, in: 0, want: false},
		{name: "bool_nonzero_true", knd: kind.Bool, in: 1, want: true},
		{name: "float_passthrough", knd: kind.Float, in: 3.14, want: 3.14},
		{name: "unknown_promotes_to_float", knd: kind.Unknown, in: 7.5, want: 7.5},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := coerceFloat64(mkMeta(tc.knd), 0, tc.in)
			if want, ok := tc.want.(decimal.Decimal); ok {
				gotDec, gotOK := got.(decimal.Decimal)
				require.True(t, gotOK, "expected decimal.Decimal, got %T", got)
				require.True(t, want.Equal(gotDec), "want %s, got %s", want, gotDec)
				return
			}
			require.Equal(t, tc.want, got)
		})
	}
}

func TestBuildCreateTableStmt_ForeignKey(t *testing.T) {
	tblDef := &schema.Table{
		Name: "film_actor",
		Cols: []*schema.Column{
			{Name: "actor_id", Kind: kind.Int, ForeignKey: &schema.FKConstraint{
				RefTable: "actor", RefCol: "actor_id",
				// Empty OnDelete/OnUpdate to exercise the CASCADE default.
			}},
			{Name: "film_id", Kind: kind.Int, Unique: true, ForeignKey: &schema.FKConstraint{
				RefTable: "film", RefCol: "film_id",
				OnDelete: "RESTRICT", OnUpdate: "SET NULL",
			}},
		},
	}
	got := buildCreateTableStmt(tablefq.New(tblDef.Name), tblDef)
	require.Contains(t, got, `CONSTRAINT "film_actor_actor_id_actor_actor_id_fk"`)
	require.Contains(t, got, `ON DELETE CASCADE ON UPDATE CASCADE`)
	require.Contains(t, got, `ON DELETE RESTRICT ON UPDATE SET NULL`)
	require.Contains(t, got, `"film_id" INTEGER UNIQUE`)
}

// Test_DiscoveryError verifies the two faces of DiscoveryError: the
// full diagnostic Error() for logs and verbose output, and the concise
// HumanError() the CLI prints.
func Test_DiscoveryError(t *testing.T) {
	cause := errors.New("tried all peers unsuccessfully. here are the results: detail dump")
	src := &source.Source{
		Handle:   "@rq",
		Location: location.Parse(drivertype.Rqlite, "rqlite://localhost:4001"),
	}
	gorqliteErr := errors.New("tried all peers unsuccessfully. here are the results:\n" +
		`   peer #0: http://rqlite1:4001/db/query failed due to ` +
		`Post "http://rqlite1:4001/db/query": dial tcp: lookup rqlite1: no such host`)

	got := rewritePeerDiscoveryError(gorqliteErr, src)

	// The concrete type must be reachable through the errz wrap, and
	// must satisfy errz.HumanReadable.
	var discErr *DiscoveryError
	require.True(t, errors.As(got, &discErr))
	var hr errz.HumanReadable
	require.True(t, errors.As(got, &hr))

	// Error(): full diagnostic, hint plus cause chain.
	require.Contains(t, got.Error(), "tried all peers unsuccessfully")
	require.Contains(t, got.Error(), "disableClusterDiscovery=true")
	require.NotContains(t, got.Error(), "sq.io",
		"user-facing messages must not embed docs URLs")

	// HumanError(): concise, self-contained, no gorqlite dump, no URL.
	human := hr.HumanError()
	require.Contains(t, human, "@rq")
	require.Contains(t, human, `"rqlite1"`)
	require.Contains(t, human, "resolvable")
	require.NotContains(t, human, "tried all peers")
	require.NotContains(t, human, "sq.io")

	// The reach variant words it differently, in both forms.
	reachErr := &DiscoveryError{
		cause: cause, Handle: "@rq", Peer: "172.17.0.2",
		UserHost: "localhost", Resolve: false,
	}
	require.Contains(t, reachErr.HumanError(), "reachable")
	require.Contains(t, reachErr.Error(), "reach advertised peer")
	require.Contains(t, reachErr.Error(), "not reachable from this host")
}

// Test_rewriteAuthError verifies the 401 rewrite and the two faces of
// AuthError: the credential-state-tailored HumanError() the CLI
// prints, and the full diagnostic Error() for logs and verbose output.
func Test_rewriteAuthError(t *testing.T) {
	gorqlite401 := errors.New("tried all peers unsuccessfully. here are the results:\n" +
		`   peer #0: http://localhost:4001/db/query?timings&level=weak&transaction ` +
		"failed due to got: 401 Unauthorized, message:")

	newSrc := func(loc string) *source.Source {
		return &source.Source{Handle: "@rq", Location: location.Parse(drivertype.Rqlite, loc)}
	}

	t.Run("nil", func(t *testing.T) {
		require.Nil(t, rewriteAuthError(nil, newSrc("rqlite://localhost:4001")))
	})

	t.Run("non-401 passes through", func(t *testing.T) {
		in := errors.New("connection refused")
		require.True(t, errors.Is(rewriteAuthError(in, newSrc("rqlite://localhost:4001")), in))
	})

	t.Run("401 without creds in location", func(t *testing.T) {
		got := rewriteAuthError(gorqlite401, newSrc("rqlite://localhost:4001?disableClusterDiscovery=true"))
		var authErr *AuthError
		require.True(t, errors.As(got, &authErr))
		require.False(t, authErr.HasCreds)
		var hr errz.HumanReadable
		require.True(t, errors.As(got, &hr))
		human := hr.HumanError()
		require.Contains(t, human, "@rq")
		require.Contains(t, human, "source has none")
		require.NotContains(t, human, "tried all peers")
		// Full diagnostic form keeps the cause chain.
		require.Contains(t, got.Error(), "401 Unauthorized")
		require.Contains(t, got.Error(), "tried all peers")
	})

	t.Run("401 with creds in location", func(t *testing.T) {
		got := rewriteAuthError(gorqlite401, newSrc("rqlite://sakila:wrongpw@localhost:4001"))
		var authErr *AuthError
		require.True(t, errors.As(got, &authErr))
		require.True(t, authErr.HasCreds)
		require.Contains(t, authErr.HumanError(), "node rejected credentials")
	})

	t.Run("unparseable location defaults to creds present", func(t *testing.T) {
		got := rewriteAuthError(gorqlite401, newSrc("rqlite://sakila:${env:PW}@localhost:4001"))
		var authErr *AuthError
		require.True(t, errors.As(got, &authErr))
		require.True(t, authErr.HasCreds)
	})

	t.Run("enrichConnError routes 401 to AuthError", func(t *testing.T) {
		got := enrichConnError(gorqlite401, newSrc("rqlite://localhost:4001"))
		var authErr *AuthError
		require.True(t, errors.As(got, &authErr))
		var discErr *DiscoveryError
		require.False(t, errors.As(got, &discErr),
			"a 401 must not be diagnosed as the discovery trap")
	})

	t.Run("same-host dial plus foreign 401 routes to AuthError", func(t *testing.T) {
		// Finding from review: the user's own node down (dial failure,
		// same host) plus a foreign peer that responded 401. The
		// discovery rewrite must decline (the 401 peer was reached)
		// and the auth rewrite gets its turn.
		mixed := errors.New("tried all peers unsuccessfully. here are the results:\n" +
			"   peer #0: http://localhost:4001/db/query failed due to " +
			`Post "http://localhost:4001/db/query": ` +
			"dial tcp 127.0.0.1:4001: connect: connection refused\n" +
			"   peer #1: http://rqlite1:4001/db/query failed due to " +
			"got: 401 Unauthorized, message:")
		got := enrichConnError(mixed, newSrc("rqlite://localhost:4001"))
		var authErr *AuthError
		require.True(t, errors.As(got, &authErr),
			"the reachable-but-unauthorized peer is an auth problem")
		var discErr *DiscoveryError
		require.False(t, errors.As(got, &discErr))
	})

	t.Run("first-match-wins: mixed dial+401 diagnoses discovery, not auth", func(t *testing.T) {
		// One peer is the unresolvable-hostname trap, another returns
		// 401. Discovery matches first; the 401 substring survives in
		// the wrapped error's text, but enrichConnError must not
		// re-wrap the result as an AuthError.
		mixed := errors.New("tried all peers unsuccessfully. here are the results:\n" +
			`   peer #0: http://rqlite1:4001/db/query failed due to ` +
			`Post "http://rqlite1:4001/db/query": dial tcp: lookup rqlite1: no such host` + "\n" +
			"   peer #1: http://rqlite2:4001/db/query failed due to got: 401 Unauthorized, message:")
		got := enrichConnError(mixed, newSrc("rqlite://localhost:4001"))
		var discErr *DiscoveryError
		require.True(t, errors.As(got, &discErr))
		var authErr *AuthError
		require.False(t, errors.As(got, &authErr),
			"first-match-wins: the discovery wrap must not be re-wrapped as auth")
	})
}

// failConnector is a database/sql connector whose Connect always fails
// with a fixed error. It backs Test_grip_MetadataEnrichment.
type failConnector struct{ err error }

func (c *failConnector) Connect(context.Context) (sqldriver.Conn, error) { return nil, c.err }
func (c *failConnector) Driver() sqldriver.Driver                        { return nil }

// Test_grip_MetadataEnrichment pins the grip-level wiring: errors from
// SourceMetadata and TableMetadata must pass through enrichConnError.
func Test_grip_MetadataEnrichment(t *testing.T) {
	gorqliteErr := errors.New("tried all peers unsuccessfully. here are the results:\n" +
		`   peer #0: http://rqlite1:4001/db/query failed due to ` +
		`Post "http://rqlite1:4001/db/query": dial tcp: lookup rqlite1: no such host`)
	db := sql.OpenDB(&failConnector{err: gorqliteErr})
	t.Cleanup(func() { _ = db.Close() })
	src := &source.Source{
		Handle:   "@rq",
		Location: location.Parse(drivertype.Rqlite, "rqlite://localhost:4001"),
	}
	g := &grip{db: db, src: src}

	_, err := g.SourceMetadata(context.Background(), false, driver.WithRowCounts)
	var discErr *DiscoveryError
	require.True(t, errors.As(err, &discErr),
		"SourceMetadata must route errors through enrichConnError, got: %v", err)

	_, err = g.TableMetadata(context.Background(), "actor", driver.WithRowCounts)
	require.True(t, errors.As(err, &discErr),
		"TableMetadata must route errors through enrichConnError, got: %v", err)
}

// TestGetTblRowCounts_Batches verifies that each count is matched to its table
// across several batches.
func TestGetTblRowCounts_Batches(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	names := make([]string, 1100)
	want := make([]int64, len(names))
	for i := range names {
		names[i] = fmt.Sprintf(`t "%d"`, i)
		want[i] = int64(i % 7)
		_, err = db.ExecContext(ctx, fmt.Sprintf(
			`CREATE TABLE %[1]s AS WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 10)
SELECT x FROM c WHERE x <= %[2]d`, stringz.DoubleQuote(names[i]), want[i],
		))
		require.NoError(t, err)
	}

	got, err := GetTblRowCounts(ctx, db, names)
	require.NoError(t, err)
	require.Equal(t, want, got)

	got, err = GetTblRowCounts(ctx, db, nil)
	require.NoError(t, err)
	require.Empty(t, got)
}

// Test_enrichingSQLDriver_ErrWrapFunc verifies the grip-level wiring:
// libsq obtains its error-wrap func via grip.SQLDriver().ErrWrapFunc()
// on the query path, and that func must apply the connection-error
// enrichments with the grip's source in scope.
func Test_enrichingSQLDriver_ErrWrapFunc(t *testing.T) {
	src := &source.Source{
		Handle:   "@rq",
		Location: location.Parse(drivertype.Rqlite, "rqlite://localhost:4001"),
	}
	g := &grip{src: src, drvrw: &enrichingSQLDriver{driveri: &driveri{}, src: src}}

	// Optional interfaces implemented by driveri must remain visible
	// through the wrapper (it embeds the concrete *driveri).
	_, ok := g.SQLDriver().(driver.ConnParamDetector)
	require.True(t, ok, "wrapper must not erase optional interfaces")

	wrapFn := g.SQLDriver().ErrWrapFunc()

	require.Nil(t, wrapFn(nil))

	gorqliteErr := errors.New("tried all peers unsuccessfully. here are the results:\n" +
		`   peer #0: http://rqlite1:4001/db/query failed due to ` +
		`Post "http://rqlite1:4001/db/query": dial tcp: lookup rqlite1: no such host`)
	got := wrapFn(gorqliteErr)
	require.Error(t, got)
	require.Contains(t, got.Error(), `"rqlite1"`)
	require.Contains(t, got.Error(), "disableClusterDiscovery=true")

	// Unrelated errors keep plain errw semantics.
	require.Contains(t, wrapFn(errors.New("boom")).Error(), "boom")
}

func Test_rewritePeerDiscoveryError(t *testing.T) {
	// fakeDNSErr builds a *net.DNSError with the given peer name.
	// All real fields of net.DNSError (Err, Server, IsTimeout, etc.)
	// are zero/false — only Name matters to the helper under test.
	fakeDNSErr := func(name string) *net.DNSError {
		return &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	// fakeDNSTimeoutErr builds a *net.DNSError representing a DNS
	// timeout (IsNotFound is false). The rewrite must pass these
	// through unchanged: they're not the cluster-discovery "no such
	// host" case the helper targets.
	fakeDNSTimeoutErr := func(name string) *net.DNSError {
		return &net.DNSError{Err: "i/o timeout", Name: name, IsTimeout: true}
	}

	const userLoc = "rqlite://localhost:4001"
	const userLocOff = "rqlite://localhost:4001?disableClusterDiscovery=true"

	testCases := []struct {
		name          string
		err           error
		loc           string
		wantRewrite   bool
		wantSubstrAll []string // every substring must appear in the rewritten msg
	}{
		{
			name:        "nil",
			err:         nil,
			loc:         userLoc,
			wantRewrite: false,
		},
		{
			name:        "non-dns error",
			err:         errors.New("connection refused"),
			loc:         userLoc,
			wantRewrite: false,
		},
		{
			name:          "discovered peer mismatch",
			err:           fakeDNSErr("rqlite1"),
			loc:           userLoc,
			wantRewrite:   true,
			wantSubstrAll: []string{"rqlite1", "localhost", "disableClusterDiscovery=true"},
		},
		{
			name: "discovered peer mismatch wrapped via fmt.Errorf",
			err: fmt.Errorf(
				"Post \"http://rqlite1:4001/db/query\": dial tcp: lookup rqlite1: %w",
				fakeDNSErr("rqlite1"),
			),
			loc:           userLoc,
			wantRewrite:   true,
			wantSubstrAll: []string{"rqlite1", "disableClusterDiscovery=true"},
		},
		{
			name:        "discovery already off",
			err:         fakeDNSErr("rqlite1"),
			loc:         userLocOff,
			wantRewrite: false,
		},
		{
			name:        "user host equals failed name",
			err:         fakeDNSErr("localhost"),
			loc:         userLoc,
			wantRewrite: false,
		},
		{
			name:        "user host equals failed name case-insensitive",
			err:         fakeDNSErr("localhost"),
			loc:         "rqlite://LOCALHOST:4001",
			wantRewrite: false,
		},
		{
			name:        "malformed url",
			err:         fakeDNSErr("rqlite1"),
			loc:         "rqlite://%zz",
			wantRewrite: false,
		},
		{
			name:        "dns timeout passes through",
			err:         fakeDNSTimeoutErr("rqlite1"),
			loc:         userLoc,
			wantRewrite: false,
		},
		{
			name:        "discovery off upper TRUE",
			err:         fakeDNSErr("rqlite1"),
			loc:         "rqlite://localhost:4001?disableClusterDiscovery=TRUE",
			wantRewrite: false,
		},

		// Text-path cases: gorqlite serializes transport errors to flat
		// strings, so no *net.DNSError is reachable via errors.As. The
		// rewrite must fire on the message text alone.
		{
			name: "serialized dns failure (the sq inspect case)",
			err: errors.New("tried all peers unsuccessfully. here are the results:\n" +
				"   peer #0: http://sakila:xxxxx@rqlite1:4001/db/query?timings&level=weak&transaction " +
				`failed due to Post "http://sakila:xxxxx@rqlite1:4001/db/query` +
				`?timings&level=weak&transaction": dial tcp: lookup rqlite1: no such host`),
			loc:         userLoc,
			wantRewrite: true,
			wantSubstrAll: []string{
				"resolve", `"rqlite1"`, `"localhost"`,
				"disableClusterDiscovery=true",
			},
		},
		{
			name: "serialized dial failure to unroutable peer ip",
			err: errors.New("tried all peers unsuccessfully. here are the results:\n" +
				"   peer #0: http://172.17.0.2:4001/db/query?timings&level=weak&transaction " +
				`failed due to Post "http://172.17.0.2:4001/db/query": ` +
				"dial tcp 172.17.0.2:4001: connect: connection refused"),
			loc:         userLoc,
			wantRewrite: true,
			wantSubstrAll: []string{
				"reach", `"172.17.0.2"`, `"localhost"`,
				"disableClusterDiscovery=true",
			},
		},
		{
			name: "serialized failure but peer host equals user host",
			err: errors.New("tried all peers unsuccessfully. here are the results:\n" +
				`   peer #0: http://localhost:4001/db/query failed due to ` +
				`Post "http://localhost:4001/db/query": ` +
				"dial tcp 127.0.0.1:4001: connect: connection refused"),
			loc:         userLoc,
			wantRewrite: false,
		},
		{
			name:        "serialized preamble without parseable peer URL",
			err:         errors.New("tried all peers unsuccessfully. here are the results: (none)"),
			loc:         userLoc,
			wantRewrite: false,
		},
		{
			// The foreign-peer scan must skip same-host peers and keep
			// looking, not give up at the first peer.
			name: "first peer same-host, second peer foreign",
			err: errors.New("tried all peers unsuccessfully. here are the results:\n" +
				`   peer #0: http://localhost:4001/db/query failed due to ` +
				"dial tcp 127.0.0.1:4001: connect: connection refused\n" +
				`   peer #1: http://rqlite1:4001/db/query failed due to ` +
				`Post "http://rqlite1:4001/db/query": dial tcp: lookup rqlite1: no such host`),
			loc:           userLoc,
			wantRewrite:   true,
			wantSubstrAll: []string{`"rqlite1"`, "disableClusterDiscovery=true"},
		},
		{
			// Eligibility is per-peer: the same-host dial failure must
			// not qualify the foreign 401 peer as the discovery trap.
			name: "same-host dial failure plus foreign 401 is not the trap",
			err: errors.New("tried all peers unsuccessfully. here are the results:\n" +
				"   peer #0: http://localhost:4001/db/query failed due to " +
				`Post "http://localhost:4001/db/query": ` +
				"dial tcp 127.0.0.1:4001: connect: connection refused\n" +
				"   peer #1: http://rqlite1:4001/db/query failed due to " +
				"got: 401 Unauthorized, message:"),
			loc:         userLoc,
			wantRewrite: false,
		},
		{
			// A canceled dial says nothing about the peer: Ctrl-C or a
			// context cancel mid-dial must not be diagnosed as the trap.
			name: "canceled dial to foreign peer is not the trap",
			err: errors.New("tried all peers unsuccessfully. here are the results:\n" +
				"   peer #0: http://rqlite1:4001/db/query failed due to " +
				`Post "http://rqlite1:4001/db/query": ` +
				"dial tcp 172.18.0.2:4001: operation was canceled"),
			loc:         userLoc,
			wantRewrite: false,
		},
		{
			// Marker matching is case-insensitive: Windows reports
			// "No such host is known".
			name: "windows-style DNS failure classifies as resolve",
			err: errors.New("tried all peers unsuccessfully. here are the results:\n" +
				"   peer #0: http://rqlite1:4001/db/query failed due to " +
				`Post "http://rqlite1:4001/db/query": ` +
				"dial tcp: lookup rqlite1: getaddrinfow: No such host is known."),
			loc:           userLoc,
			wantRewrite:   true,
			wantSubstrAll: []string{"resolve advertised peer", `"rqlite1"`},
		},
		{
			// The scan skips ineligible foreign peers (HTTP-level
			// failure) and keeps looking for a trap-shaped one.
			name: "foreign 401 peer first, foreign DNS peer second",
			err: errors.New("tried all peers unsuccessfully. here are the results:\n" +
				"   peer #0: http://rqlite1:4001/db/query failed due to " +
				"got: 401 Unauthorized, message:\n" +
				"   peer #1: http://rqlite2:4001/db/query failed due to " +
				`Post "http://rqlite2:4001/db/query": dial tcp: lookup rqlite2: no such host`),
			loc:           userLoc,
			wantRewrite:   true,
			wantSubstrAll: []string{"resolve advertised peer", `"rqlite2"`},
		},
		{
			// Resolve must come from the chosen peer's own failure
			// segment, not the whole text: the first foreign peer here
			// failed a dial (reach), while a later peer failed DNS.
			name: "mixed failure classes: verb follows the chosen peer",
			err: errors.New("tried all peers unsuccessfully. here are the results:\n" +
				"   peer #0: http://172.17.0.2:4001/db/query failed due to " +
				`Post "http://172.17.0.2:4001/db/query": ` +
				"dial tcp 172.17.0.2:4001: connect: connection refused\n" +
				`   peer #1: http://rqlite1:4001/db/query failed due to ` +
				`Post "http://rqlite1:4001/db/query": dial tcp: lookup rqlite1: no such host`),
			loc:           userLoc,
			wantRewrite:   true,
			wantSubstrAll: []string{"reach advertised peer", `"172.17.0.2"`},
		},
		{
			// "localhost" vs "127.0.0.1" is not the discovery trap: a
			// local node legitimately advertises loopback, and a dial
			// failure there just means the node is down.
			name: "loopback peer equals loopback user host despite differing strings",
			err: errors.New("tried all peers unsuccessfully. here are the results:\n" +
				`   peer #0: http://127.0.0.1:4001/db/query failed due to ` +
				`Post "http://127.0.0.1:4001/db/query": ` +
				"dial tcp 127.0.0.1:4001: connect: connection refused"),
			loc:         userLoc,
			wantRewrite: false,
		},
		{
			// A 401 from a reachable foreign peer is an auth problem,
			// not the discovery trap; suggesting disableClusterDiscovery
			// would be wrong. rewriteAuthError handles it instead.
			name: "serialized 401 from foreign peer is not the discovery trap",
			err: errors.New("tried all peers unsuccessfully. here are the results:\n" +
				`   peer #0: http://rqlite1:4001/db/query failed due to ` +
				"got: 401 Unauthorized, message:"),
			loc:         userLoc,
			wantRewrite: false,
		},
		{
			name: "serialized failure with discovery already off",
			err: errors.New("tried all peers unsuccessfully. here are the results:\n" +
				`   peer #0: http://rqlite1:4001/db/query failed due to ` +
				`Post "http://rqlite1:4001/db/query": dial tcp: lookup rqlite1: no such host`),
			loc:         userLocOff,
			wantRewrite: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			src := &source.Source{Handle: "@rq", Location: location.Parse(drivertype.Rqlite, tc.loc)}
			got := rewritePeerDiscoveryError(tc.err, src)

			if tc.err == nil {
				require.Nil(t, got)
				return
			}

			// errors.As must still find the underlying *net.DNSError
			// (when there was one) — the rewrite must not break
			// downstream classification.
			var dnsErr *net.DNSError
			origHadDNS := errors.As(tc.err, &dnsErr)
			if origHadDNS {
				var afterDNS *net.DNSError
				require.True(t, errors.As(got, &afterDNS),
					"errors.As must still reach *net.DNSError after rewrite")
				require.Equal(t, dnsErr.Name, afterDNS.Name)
			}

			if !tc.wantRewrite {
				// Pass-through: helper must return the original error
				// unchanged so callers can errors.Is against it.
				require.True(t, errors.Is(got, tc.err),
					"expected pass-through (errors.Is), got rewritten: %v", got)
				return
			}

			msg := got.Error()
			for _, sub := range tc.wantSubstrAll {
				require.Contains(t, msg, sub, "rewritten message missing substring %q: %s", sub, msg)
			}
		})
	}
}

func TestParseSemver(t *testing.T) {
	testCases := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "3.45.1", want: "v3.45.1"}, // rqlite reports its SQLite version
		{raw: "3.46.0", want: "v3.46.0"},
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

// TestListTableNames_SqlitePrefix verifies that only SQLite's internal tables,
// whose names start with "sqlite_", are filtered from the table listing. The
// filter was NOT LIKE 'sqlite_%', in which "_" matches any character, and
// LIKE ignores ASCII case, so it also dropped user tables and views such as
// "sqlite1data", "sqliteXview" and "SQLiteInfo".
// rqlite speaks SQLite's SQL, so the listing query runs here against an
// in-memory SQLite database, rather than a shared rqlite server. See #1534.
func TestListTableNames_SqlitePrefix(t *testing.T) {
	ctx := context.Background()

	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	// Each connection to ":memory:" gets its own database, so use only one.
	db.SetMaxOpenConns(1)

	for _, stmt := range []string{
		// AUTOINCREMENT, plus a row, creates the internal sqlite_sequence
		// table, which must stay filtered.
		`CREATE TABLE parent (id INTEGER PRIMARY KEY AUTOINCREMENT)`,
		`INSERT INTO parent DEFAULT VALUES`,
		`CREATE TABLE sqlite1data (v INTEGER)`,
		`CREATE TABLE SQLiteInfo (v INTEGER)`,
		`CREATE VIEW sqliteXview AS SELECT 1 AS x`,
	} {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}

	var seq int
	require.NoError(t, db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE name = 'sqlite_sequence'`).Scan(&seq))
	require.Equal(t, 1, seq, "test setup must create sqlite_sequence, to check that it's filtered")

	d := &driveri{}

	got, err := d.ListTableNames(ctx, db, "", true, true)
	require.NoError(t, err)
	require.Equal(t, []string{"SQLiteInfo", "parent", "sqlite1data", "sqliteXview"}, got)

	got, err = d.ListTableNames(ctx, db, "", true, false)
	require.NoError(t, err)
	require.Equal(t, []string{"SQLiteInfo", "parent", "sqlite1data"}, got)

	got, err = d.ListTableNames(ctx, db, "", false, true)
	require.NoError(t, err)
	require.Equal(t, []string{"sqliteXview"}, got)

	got, err = d.ListTableNames(ctx, db, "main", true, true)
	require.NoError(t, err)
	require.Equal(t, []string{"SQLiteInfo", "parent", "sqlite1data", "sqliteXview"}, got)
}

func TestMetadataForeignKeysAndIndexes(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	for _, stmt := range []string{
		`CREATE TABLE parent (
			id INTEGER PRIMARY KEY,
			code TEXT NOT NULL UNIQUE,
			name TEXT
		)`,
		`CREATE INDEX idx_parent_name ON parent(name)`,
		`CREATE TABLE child (
			id INTEGER PRIMARY KEY,
			parent_id INTEGER NOT NULL REFERENCES parent(id) ON DELETE CASCADE ON UPDATE NO ACTION,
			label TEXT
		)`,
		`CREATE INDEX idx_child_parent ON child(parent_id)`,
		`CREATE VIEW child_view AS SELECT id, parent_id FROM child`,
	} {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}

	// Single-table path: parent should have incoming FK, unique constraint, and indexes.
	parentMeta, err := getTableMetadata(ctx, db, "parent", driver.WithRowCounts)
	require.NoError(t, err)
	require.NotNil(t, parentMeta.FK)
	require.Empty(t, parentMeta.FK.Outgoing)
	require.Len(t, parentMeta.FK.Incoming, 1)
	require.Equal(t, "child", parentMeta.FK.Incoming[0].Table)
	require.Equal(t, "parent", parentMeta.FK.Incoming[0].RefTable)
	require.Equal(t, []string{"parent_id"}, parentMeta.FK.Incoming[0].Columns)
	require.Equal(t, []string{"id"}, parentMeta.FK.Incoming[0].RefColumns)
	require.Equal(t, "CASCADE", parentMeta.FK.Incoming[0].OnDelete)

	require.Len(t, parentMeta.UniqueConstraints, 1)
	require.Equal(t, []string{"code"}, parentMeta.UniqueConstraints[0].Columns)
	require.GreaterOrEqual(t, len(parentMeta.Indexes), 2)

	var foundNameIdx bool
	for _, idx := range parentMeta.Indexes {
		if idx.Name == "idx_parent_name" {
			foundNameIdx = true
			require.Equal(t, []string{"name"}, idx.Columns)
			require.False(t, idx.Unique)
			require.False(t, idx.Primary)
		}
	}
	require.True(t, foundNameIdx, "expected idx_parent_name in parent indexes")

	// Single-table path: child should have outgoing FK and index.
	childMeta, err := getTableMetadata(ctx, db, "child", driver.WithRowCounts)
	require.NoError(t, err)
	require.NotNil(t, childMeta.FK)
	require.Len(t, childMeta.FK.Outgoing, 1)
	require.Equal(t, "parent", childMeta.FK.Outgoing[0].RefTable)
	require.Equal(t, []string{"parent_id"}, childMeta.FK.Outgoing[0].Columns)
	require.Empty(t, childMeta.FK.Incoming)
	require.Len(t, childMeta.Indexes, 1)
	require.Equal(t, "idx_child_parent", childMeta.Indexes[0].Name)

	// Bulk path + LinkForeignKeys: source metadata should populate both outgoing and incoming FKs,
	// unique constraints, and indexes for tables while skipping views cleanly.
	allTables, err := getAllTableMetadata(ctx, db, "main", driver.WithRowCounts)
	require.NoError(t, err)

	srcMeta := &metadata.Source{Tables: allTables}
	metadata.LinkForeignKeys(lg.FromContext(ctx), srcMeta)

	byName := map[string]*metadata.Table{}
	for _, tbl := range srcMeta.Tables {
		byName[tbl.Name] = tbl
	}

	require.NotNil(t, byName["parent"])
	require.NotNil(t, byName["parent"].FK)
	require.Len(t, byName["parent"].FK.Incoming, 1)
	require.Equal(t, "child", byName["parent"].FK.Incoming[0].Table)
	require.Len(t, byName["parent"].UniqueConstraints, 1)
	require.GreaterOrEqual(t, len(byName["parent"].Indexes), 2)

	require.NotNil(t, byName["child"])
	require.NotNil(t, byName["child"].FK)
	require.Len(t, byName["child"].FK.Outgoing, 1)
	require.Equal(t, "parent", byName["child"].FK.Outgoing[0].RefTable)
	require.Len(t, byName["child"].Indexes, 1)

	require.NotNil(t, byName["child_view"])
	require.Nil(t, byName["child_view"].FK)
	require.Empty(t, byName["child_view"].Indexes)
}

// TestMetadataForeignKeys_ImplicitTarget tests foreign keys declared without
// target columns, such as "REFERENCES parent". They target the parent's primary
// key, and SQLite reports each target column as NULL.
func TestMetadataForeignKeys_ImplicitTarget(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	for _, stmt := range []string{
		`CREATE TABLE parent (id INTEGER PRIMARY KEY)`,
		`CREATE TABLE child (parent_id INTEGER REFERENCES parent)`,
		// The primary key order differs from the column order.
		`CREATE TABLE parent2 (a INTEGER, b INTEGER, PRIMARY KEY (b, a))`,
		`CREATE TABLE child2 (x INTEGER, y INTEGER, FOREIGN KEY (x, y) REFERENCES parent2)`,
		// SQLite allows a foreign key to a table that doesn't exist.
		`CREATE TABLE orphan (missing_id INTEGER REFERENCES missing)`,
	} {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}

	allTables, err := getAllTableMetadata(ctx, db, "main", driver.WithRowCounts)
	require.NoError(t, err)
	metadata.LinkForeignKeys(lg.FromContext(ctx), &metadata.Source{Tables: allTables})
	bulk := map[string]*metadata.Table{}
	for _, tbl := range allTables {
		bulk[tbl.Name] = tbl
	}

	testCases := []struct {
		child, parent    string
		columns, refCols []string
	}{
		{"child", "parent", []string{"parent_id"}, []string{"id"}},
		{"child2", "parent2", []string{"x", "y"}, []string{"b", "a"}},
		{"orphan", "", []string{"missing_id"}, []string{""}},
	}
	for _, tc := range testCases {
		single, err := getTableMetadata(ctx, db, tc.child, driver.WithRowCounts)
		require.NoError(t, err)
		for _, tbl := range []*metadata.Table{single, bulk[tc.child]} {
			require.NotNil(t, tbl.FK)
			require.Len(t, tbl.FK.Outgoing, 1)
			require.Equal(t, tc.columns, tbl.FK.Outgoing[0].Columns)
			require.Equal(t, tc.refCols, tbl.FK.Outgoing[0].RefColumns)
		}

		if tc.parent == "" {
			continue
		}
		single, err = getTableMetadata(ctx, db, tc.parent, driver.WithRowCounts)
		require.NoError(t, err)
		for _, tbl := range []*metadata.Table{single, bulk[tc.parent]} {
			require.NotNil(t, tbl.FK)
			require.Len(t, tbl.FK.Incoming, 1)
			require.Equal(t, tc.child, tbl.FK.Incoming[0].Table)
			require.Equal(t, tc.columns, tbl.FK.Incoming[0].Columns)
			require.Equal(t, tc.refCols, tbl.FK.Incoming[0].RefColumns)
		}
	}
}

// countingDB is a sqlz.DB that counts the queries made through it. Over
// rqlite's HTTP API, each query is a request.
type countingDB struct {
	sqlz.DB
	queries int
}

func (c *countingDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.queries++
	return c.DB.QueryContext(ctx, query, args...)
}

func (c *countingDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	c.queries++
	return c.DB.QueryRowContext(ctx, query, args...)
}

// TestMetadata_QueryCount verifies that reading a source's metadata doesn't take
// more queries when it has more tables, and that reading a table's doesn't take
// more when it has more indexes (gh2262).
func TestMetadata_QueryCount(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	count := func(tables, indexes int) (srcQueries, tblQueries int) {
		db, err := sql.Open("sqlite3", ":memory:")
		require.NoError(t, err)
		defer func() { require.NoError(t, db.Close()) }()
		db.SetMaxOpenConns(1)

		_, err = db.ExecContext(ctx, `CREATE TABLE parent (id INTEGER PRIMARY KEY)`)
		require.NoError(t, err)
		for i := range tables {
			_, err = db.ExecContext(ctx, fmt.Sprintf(
				`CREATE TABLE t%d (a INTEGER REFERENCES parent, b TEXT UNIQUE)`, i,
			))
			require.NoError(t, err)
			for j := range indexes {
				_, err = db.ExecContext(ctx, fmt.Sprintf(`CREATE INDEX t%d_%d ON t%d (a, b)`, i, j, i))
				require.NoError(t, err)
			}
		}

		cdb := &countingDB{DB: db}
		all, err := getAllTableMetadata(ctx, cdb, "main", driver.WithRowCounts)
		require.NoError(t, err)
		require.Len(t, all, tables+1)
		for _, tbl := range all[1:] {
			require.NotNil(t, tbl.FK, tbl.Name)
			require.Len(t, tbl.FK.Outgoing, 1)
			require.Len(t, tbl.UniqueConstraints, 1)
			require.Len(t, tbl.Indexes, indexes+1)
		}
		srcQueries, cdb.queries = cdb.queries, 0

		tbl, err := getTableMetadata(ctx, cdb, "t0", driver.WithRowCounts)
		require.NoError(t, err)
		require.Len(t, tbl.Indexes, indexes+1)
		return srcQueries, cdb.queries
	}

	fewSource, fewTable := count(2, 1)
	manySource, manyTable := count(20, 5)
	require.Equal(t, fewSource, manySource, "source")
	require.Equal(t, fewTable, manyTable, "table")
}

// TestMetadata_BulkMatchesSingleTable verifies that inspecting a source reports
// the same keys and indexes as inspecting each of its tables.
func TestMetadata_BulkMatchesSingleTable(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	for _, stmt := range []string{
		`CREATE TABLE a (x INTEGER, y TEXT, z TEXT, PRIMARY KEY (y, x), UNIQUE (z, x))`,
		`CREATE TABLE b (
			id INTEGER PRIMARY KEY,
			x INTEGER, y TEXT,
			a2 INTEGER REFERENCES b (id) ON DELETE SET NULL,
			FOREIGN KEY (y, x) REFERENCES a (y, x) ON UPDATE CASCADE
		)`,
		`CREATE UNIQUE INDEX b_xy ON b (y, x)`,
		`CREATE INDEX b_mixed ON b (lower(y), x)`,
		// An index with only expression keys isn't reported.
		`CREATE INDEX b_expr ON b (lower(y))`,
		`CREATE TABLE "odd ""name""" (v TEXT UNIQUE)`,
		`CREATE TABLE plain (v TEXT)`,
		`CREATE VIEW b_view AS SELECT * FROM b`,
	} {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}

	all, err := getAllTableMetadata(ctx, db, "main", driver.WithRowCounts)
	require.NoError(t, err)
	require.Len(t, all, 5)
	metadata.LinkForeignKeys(lg.FromContext(ctx), &metadata.Source{Tables: all})
	for _, bulk := range all {
		single, err := getTableMetadata(ctx, db, bulk.Name, driver.WithRowCounts)
		require.NoError(t, err)
		require.Equal(t, single.FK, bulk.FK, bulk.Name)
		require.Equal(t, single.UniqueConstraints, bulk.UniqueConstraints, bulk.Name)
		require.Equal(t, single.Indexes, bulk.Indexes, bulk.Name)
	}

	b := (&metadata.Source{Tables: all}).Table("b")
	require.Len(t, b.FK.Outgoing, 2)
	require.Len(t, b.FK.Incoming, 1)
	gotIndexes := map[string][]string{}
	for _, idx := range b.Indexes {
		gotIndexes[idx.Name] = idx.Columns
	}
	require.Equal(t, map[string][]string{"b_xy": {"y", "x"}, "b_mixed": {"", "x"}}, gotIndexes)
}

// TestMetadataForeignKeys_CaseInsensitive tests a REFERENCES clause that spells
// the parent table's name in a different case, for a table that's also
// inspected under a different case (gh1311).
func TestMetadataForeignKeys_CaseInsensitive(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)

	for _, stmt := range []string{
		`CREATE TABLE parent (id INTEGER PRIMARY KEY, code TEXT UNIQUE)`,
		`CREATE TABLE child (parent_id INTEGER REFERENCES PARENT)`,
	} {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}

	allTables, err := getAllTableMetadata(ctx, db, "main", driver.WithRowCounts)
	require.NoError(t, err)
	srcMeta := &metadata.Source{Tables: allTables}
	metadata.LinkForeignKeys(lg.FromContext(ctx), srcMeta)
	single, err := getTableMetadata(ctx, db, "Parent", driver.WithRowCounts)
	require.NoError(t, err)

	for _, parent := range []*metadata.Table{single, srcMeta.Table("parent")} {
		require.NotNil(t, parent)
		require.Equal(t, "parent", parent.Name)
		require.NotNil(t, parent.FK)
		require.Len(t, parent.FK.Incoming, 1)
		require.Equal(t, "child", parent.FK.Incoming[0].Table)
		require.Equal(t, "parent", parent.FK.Incoming[0].RefTable)
		require.Equal(t, []string{"id"}, parent.FK.Incoming[0].RefColumns)
		require.Len(t, parent.Indexes, 1)
		require.Equal(t, "parent", parent.Indexes[0].Table)
		require.Len(t, parent.UniqueConstraints, 1)
		require.Equal(t, "parent", parent.UniqueConstraints[0].Table)
	}
}

// TestBuildCreateTableStmt_EmptyColName verifies that a column named "" isn't
// made the primary key of a table that has none (gh2296).
func TestBuildCreateTableStmt_EmptyColName(t *testing.T) {
	tblDef := schema.NewTable("data", []string{"", "a"}, []kind.Kind{kind.Int, kind.Int})
	require.NotContains(t, buildCreateTableStmt(tablefq.New(tblDef.Name), tblDef), "PRIMARY KEY")

	tblDef.PKColName = "a"
	require.Contains(t, buildCreateTableStmt(tablefq.New(tblDef.Name), tblDef), `"a" INTEGER PRIMARY KEY`)
}
