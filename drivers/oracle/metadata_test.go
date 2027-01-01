package oracle_test

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// upperAll returns a copy of ss with each element uppercased. Oracle
// stores unquoted identifiers as upper case, so FK metadata round-trips
// in upper. Asserting against upper(want) keeps the literals in the
// test readable in their declared form.
func upperAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = strings.ToUpper(s)
	}
	return out
}

// TestInspectDeclaredColumnTypes_Oracle verifies that inspect reports declared
// type parameters rather than storage lengths from USER_TAB_COLS, and the
// type name without parameters as the base type. See
// https://github.com/neilotoole/sq/issues/1286 and
// https://github.com/neilotoole/sq/issues/1287.
func TestInspectDeclaredColumnTypes_Oracle(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.Ora) {
		t.Skip("Oracle Sakila source not configured")
	}
	src := th.Source(sakila.Ora)
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("decl_types")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+tbl+" ("+
			"ts TIMESTAMP(6), n NUMBER, i INTEGER, n_star NUMBER(*,2), b BLOB, "+
			"char_len VARCHAR2(10 CHAR), byte_len VARCHAR2(10 BYTE), default_len VARCHAR2(10), "+
			"char_char CHAR(3 CHAR), "+
			"nchar_len NCHAR(5), nvarchar_len NVARCHAR2(20), "+
			"raw_len RAW(16), urowid_len UROWID(100), weight FLOAT(10), "+
			"tstz TIMESTAMP(6) WITH TIME ZONE, tsltz TIMESTAMP(6) WITH LOCAL TIME ZONE, "+
			"ids INTERVAL DAY(2) TO SECOND(6))")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

	md, err := th.Open(src).TableMetadata(th.Context, strings.ToUpper(tbl), driver.MetadataOpts{})
	require.NoError(t, err)

	tests := []struct {
		name     string
		wantBase string
		wantType string
		wantKind kind.Kind
	}{
		{"ts", "TIMESTAMP", "TIMESTAMP(6)", kind.Datetime},
		{"tstz", "TIMESTAMP", "TIMESTAMP(6) WITH TIME ZONE", kind.Datetime},
		{"tsltz", "TIMESTAMP", "TIMESTAMP(6) WITH LOCAL TIME ZONE", kind.Datetime},
		{"ids", "INTERVAL DAY TO SECOND", "INTERVAL DAY(2) TO SECOND(6)", kind.Text},
		{"n", "NUMBER", "NUMBER", kind.Decimal},
		{"i", "NUMBER", "NUMBER(*,0)", kind.Decimal},
		{"n_star", "NUMBER", "NUMBER(*,2)", kind.Decimal},
		{"b", "BLOB", "BLOB", kind.Bytes},
		{"char_len", "VARCHAR2", "VARCHAR2(10 CHAR)", kind.Text},
		{"byte_len", "VARCHAR2", "VARCHAR2(10)", kind.Text},
		{"default_len", "VARCHAR2", "VARCHAR2(10)", kind.Text},
		{"char_char", "CHAR", "CHAR(3 CHAR)", kind.Text},
		{"nchar_len", "NCHAR", "NCHAR(5)", kind.Text},
		{"nvarchar_len", "NVARCHAR2", "NVARCHAR2(20)", kind.Text},
		{"raw_len", "RAW", "RAW(16)", kind.Bytes},
		{"urowid_len", "UROWID", "UROWID(100)", kind.Text},
		{"weight", "FLOAT", "FLOAT(10)", kind.Float},
	}
	for _, tc := range tests {
		col := findColumn(t, md, tc.name)
		require.Equal(t, tc.wantBase, col.BaseType, tc.name)
		require.Equal(t, tc.wantType, col.ColumnType, tc.name)
		require.Equal(t, tc.wantKind, col.Kind, tc.name)
	}
	require.Equal(t, &sqlz.TypeParams{Length: new(int64(100))}, findColumn(t, md, "urowid_len").TypeParams)
	require.Equal(t, &sqlz.TypeParams{BinaryPrecision: new(int64(10))}, findColumn(t, md, "weight").TypeParams)

	// VECTOR columns require Oracle 23ai (23.4+). Older servers skip only
	// this subtest; the declared-type assertions above still pass.
	t.Run("vector", func(t *testing.T) {
		t.Parallel()
		if !th.DBSemverAtLeast(sakila.Ora, "v23.4.0") {
			t.Skip("VECTOR columns require Oracle >= 23.4")
		}
		_, err := db.ExecContext(th.Context,
			"ALTER TABLE "+tbl+" ADD (vec VECTOR(3, FLOAT32))")
		require.NoError(t, err)

		md, err := th.Open(src).TableMetadata(th.Context, strings.ToUpper(tbl), driver.MetadataOpts{})
		require.NoError(t, err)
		vec := findColumn(t, md, "vec")
		// VECTOR_INFO keeps the dictionary form, including the default density.
		require.Equal(t, "VECTOR", vec.BaseType)
		require.Equal(t, "VECTOR(3,FLOAT32,DENSE)", vec.ColumnType)
		require.Equal(t, kind.Unknown, vec.Kind)
	})

	// A length declared without BYTE or CHAR takes the semantics of
	// NLS_LENGTH_SEMANTICS. On a database whose default is CHAR, a bare
	// VARCHAR2(10) is a character-semantics column, and is reported with the
	// CHAR qualifier.
	t.Run("char_default_semantics", func(t *testing.T) {
		t.Parallel()

		charTbl := stringz.UniqTableName("decl_char_default")
		// ALTER SESSION changes the pooled connection, which other tests
		// reuse. The block runs on a single session, and restores the
		// original setting whether or not CREATE TABLE succeeds.
		_, err := db.ExecContext(th.Context, `DECLARE
  orig VARCHAR2(10);
BEGIN
  SELECT value INTO orig FROM nls_session_parameters
    WHERE parameter = 'NLS_LENGTH_SEMANTICS';
  EXECUTE IMMEDIATE 'ALTER SESSION SET NLS_LENGTH_SEMANTICS = CHAR';
  BEGIN
    EXECUTE IMMEDIATE 'CREATE TABLE `+charTbl+` (vc VARCHAR2(10), ch CHAR(3))';
  EXCEPTION
    WHEN OTHERS THEN
      EXECUTE IMMEDIATE 'ALTER SESSION SET NLS_LENGTH_SEMANTICS = ' || orig;
      RAISE;
  END;
  EXECUTE IMMEDIATE 'ALTER SESSION SET NLS_LENGTH_SEMANTICS = ' || orig;
END;`)
		require.NoError(t, err)
		t.Cleanup(func() { th.DropTable(src, tablefq.New(charTbl)) })

		md, err := th.Open(src).TableMetadata(th.Context, strings.ToUpper(charTbl), driver.MetadataOpts{})
		require.NoError(t, err)
		vc, ch := findColumn(t, md, "vc"), findColumn(t, md, "ch")
		require.Equal(t, "VARCHAR2", vc.BaseType)
		require.Equal(t, "VARCHAR2(10 CHAR)", vc.ColumnType)
		require.Equal(t, &sqlz.TypeParams{Length: new(int64(10)), LengthUnit: "char"}, vc.TypeParams)
		require.Equal(t, "CHAR", ch.BaseType)
		require.Equal(t, "CHAR(3 CHAR)", ch.ColumnType)
		require.Equal(t, &sqlz.TypeParams{Length: new(int64(3)), LengthUnit: "char"}, ch.TypeParams)
	})
}

// TestInspectColumnDefaults_Oracle exercises LONG defaults and views on both
// inspect paths, then replays the reported defaults and checks the values.
func TestInspectColumnDefaults_Oracle(t *testing.T) {
	th, src, _, grip, db := testh.NewWith(t, sakila.Ora)

	tbl := stringz.UniqTableName("decl_defaults")
	view := stringz.UniqTableName("defaults_view")
	// Each literal fits Oracle's 4000-byte limit. The complete default
	// exceeds that limit and uses ASCII so its size is independent of charset.
	literal := "'" + strings.Repeat("x", 3000) + "'"
	longExpr := "(LENGTH(" + literal + ") + LENGTH(" + literal + "))"
	const backslashLiteral = `'one\two'`
	_, err := db.ExecContext(th.Context, "CREATE TABLE "+tbl+" ("+
		"no_default NUMBER, explicit_null NUMBER DEFAULT NULL, "+
		"empty_text VARCHAR2(20) DEFAULT '', backslash_text VARCHAR2(20) DEFAULT "+backslashLiteral+", "+
		"quoted VARCHAR2(20) DEFAULT 'it''s  ' \n\t, "+
		"long_expr NUMBER(5) DEFAULT "+longExpr+", "+
		"id NUMBER GENERATED BY DEFAULT AS IDENTITY, "+
		"generated NUMBER GENERATED ALWAYS AS (long_expr * 2) VIRTUAL)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })
	_, err = db.ExecContext(th.Context,
		"CREATE VIEW "+view+" AS SELECT explicit_null, quoted, long_expr, generated FROM "+tbl)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, dropErr := db.ExecContext(th.Context, "DROP VIEW "+view)
		require.NoError(t, dropErr)
	})

	tableMeta, err := grip.TableMetadata(th.Context, strings.ToUpper(tbl), driver.MetadataOpts{})
	require.NoError(t, err)
	viewMeta, err := grip.TableMetadata(th.Context, strings.ToUpper(view), driver.MetadataOpts{})
	require.NoError(t, err)
	sourceMeta, err := th.SourceMetadata(src)
	require.NoError(t, err)
	for _, md := range []*metadata.Table{tableMeta, sourceMeta.Table(strings.ToUpper(tbl))} {
		require.NotNil(t, md)
		require.Empty(t, findColumn(t, md, "no_default").DefaultValue)
		require.Equal(t, "NULL", findColumn(t, md, "explicit_null").DefaultValue)
		require.Equal(t, "''", findColumn(t, md, "empty_text").DefaultValue)
		require.Equal(t, backslashLiteral, findColumn(t, md, "backslash_text").DefaultValue)
		require.Equal(t, "'it''s  '", findColumn(t, md, "quoted").DefaultValue)
		require.Equal(t, longExpr, findColumn(t, md, "long_expr").DefaultValue)
		id, gen := findColumn(t, md, "id"), findColumn(t, md, "generated")
		require.True(t, id.Identity)
		require.Empty(t, id.DefaultValue)
		require.True(t, gen.Generated)
		require.Equal(t, `"LONG_EXPR"*2`, gen.GeneratedExpr)
		require.Empty(t, gen.DefaultValue)
	}
	for _, md := range []*metadata.Table{viewMeta, sourceMeta.Table(strings.ToUpper(view))} {
		require.NotNil(t, md)
		for _, col := range md.Columns {
			require.Empty(t, col.DefaultValue, col.Name)
			require.Empty(t, col.GeneratedExpr, col.Name)
		}
		longCol := findColumn(t, md, "long_expr")
		require.Equal(t, "NUMBER(5,0)", longCol.ColumnType)
		require.Equal(t, &sqlz.TypeParams{Precision: new(int64(5)), Scale: new(int64(0))}, longCol.TypeParams)
	}

	replay := stringz.UniqTableName("defaults_replay")
	decls := []string{"id NUMBER"}
	for _, name := range []string{"explicit_null", "empty_text", "backslash_text", "quoted", "long_expr"} {
		col := findColumn(t, tableMeta, name)
		decls = append(decls, col.Name+" "+col.ColumnType+" DEFAULT "+col.DefaultValue)
	}
	_, err = db.ExecContext(th.Context, "CREATE TABLE "+replay+" ("+strings.Join(decls, ", ")+")")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(replay)) })
	_, err = db.ExecContext(th.Context, "INSERT INTO "+replay+" (id) VALUES (1)")
	require.NoError(t, err)
	var isNull, length int
	var empty sql.NullString
	var backslash, quoted string
	err = db.QueryRowContext(th.Context,
		"SELECT CASE WHEN explicit_null IS NULL THEN 1 ELSE 0 END, empty_text, backslash_text, quoted, long_expr FROM "+
			replay).
		Scan(&isNull, &empty, &backslash, &quoted, &length)
	require.NoError(t, err)
	require.Equal(t, 1, isNull)
	require.False(t, empty.Valid)
	require.Equal(t, `one\two`, backslash)
	require.Equal(t, "it's  ", quoted)
	require.Equal(t, 6000, length)
}

// TestInspectDefaultComments_Oracle checks that replay preserves the column
// definition after a line comment and that quoting survives both inspect paths.
func TestInspectDefaultComments_Oracle(t *testing.T) {
	th, src, _, grip, db := testh.NewWith(t, sakila.Ora)

	const quoted = "'it''s -- literal  '"
	const block = "8 /* -- block */"
	const multiline = "'first\n-- second'"
	const alternative = "q'[that's -- the first line\r\nsecond line]'"
	tbl := stringz.UniqTableName("default_comments")
	_, err := db.ExecContext(th.Context, "CREATE TABLE "+tbl+" ("+
		"a NUMBER DEFAULT 7 -- seven\n    NOT NULL, "+
		"quoted VARCHAR2(40) DEFAULT "+quoted+" , "+
		"block_n NUMBER DEFAULT "+block+"   NOT NULL, "+
		"multiline VARCHAR2(40) DEFAULT "+multiline+" , "+
		"alternative VARCHAR2(40) DEFAULT "+alternative+" )")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

	for _, path := range []struct {
		name    string
		inspect func(string) (*metadata.Table, error)
	}{
		{"table", func(name string) (*metadata.Table, error) {
			return grip.TableMetadata(th.Context, name, driver.MetadataOpts{})
		}},
		{"source", func(name string) (*metadata.Table, error) {
			md, err := th.SourceMetadata(src)
			if err != nil {
				return nil, err
			}
			return md.Table(name), nil
		}},
	} {
		t.Run(path.name, func(t *testing.T) {
			md, err := path.inspect(strings.ToUpper(tbl))
			require.NoError(t, err)
			require.NotNil(t, md)
			a := findColumn(t, md, "a")
			require.Equal(t, quoted, findColumn(t, md, "quoted").DefaultValue)
			require.Equal(t, block, findColumn(t, md, "block_n").DefaultValue)
			require.Equal(t, multiline, findColumn(t, md, "multiline").DefaultValue)
			require.Equal(t, alternative, findColumn(t, md, "alternative").DefaultValue)

			replay := stringz.UniqTableName("comment_replay")
			_, err = db.ExecContext(th.Context, "CREATE TABLE "+replay+" (a "+a.ColumnType+
				" DEFAULT "+a.DefaultValue+" NOT NULL, b NUMBER\n)")
			require.NoError(t, err)
			t.Cleanup(func() { th.DropTable(src, tablefq.New(replay)) })

			replayed, err := path.inspect(strings.ToUpper(replay))
			require.NoError(t, err)
			require.NotNil(t, replayed)
			replayedA := findColumn(t, replayed, "a")
			require.False(t, replayedA.Nullable)
			require.Equal(t, a.DefaultValue, replayedA.DefaultValue)
			require.NotNil(t, replayed.Column("B"))

			_, err = db.ExecContext(th.Context, "INSERT INTO "+replay+" (a, b) VALUES (NULL, 2)")
			require.ErrorContains(t, err, "ORA-01400")
			_, err = db.ExecContext(th.Context, "INSERT INTO "+replay+" (b) VALUES (1)")
			require.NoError(t, err)
			var gotA, gotB int
			require.NoError(t, db.QueryRowContext(th.Context, "SELECT a, b FROM "+replay).Scan(&gotA, &gotB))
			require.Equal(t, 7, gotA)
			require.Equal(t, 1, gotB)
			require.Equal(t, "7 -- seven\n", a.DefaultValue)
		})
	}
}

// TestInspectBaseType_Sakila_Oracle verifies that inspecting the Sakila
// source sets base_type on every column of every Sakila table and view, as
// the type name without parameters. It reads the existing schema and creates
// nothing. See https://github.com/neilotoole/sq/issues/1287.
func TestInspectBaseType_Sakila_Oracle(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.Ora) {
		t.Skip("Oracle Sakila source not configured")
	}
	src := th.Source(sakila.Ora)

	md, err := th.SourceMetadata(src)
	require.NoError(t, err)

	// Check only the Sakila objects. Other tests in this package create and
	// drop tables in the same schema concurrently, and a table dropped
	// partway through the scan can come back with no columns.
	byName := make(map[string]*metadata.Table, len(md.Tables))
	for _, tbl := range md.Tables {
		byName[strings.ToUpper(tbl.Name)] = tbl
	}
	for _, name := range sakila.AllTblsViews() {
		tbl := byName[strings.ToUpper(name)]
		require.NotNil(t, tbl, "Sakila object %s not found", name)
		require.NotEmpty(t, tbl.Columns, "Sakila object %s", name)
		for _, col := range tbl.Columns {
			require.NotEmpty(t, col.BaseType, "%s.%s", tbl.Name, col.Name)
			require.NotContains(t, col.BaseType, "(", "%s.%s", tbl.Name, col.Name)
		}
	}

	// Spot-check columns whose base type differs from the column type.
	staff := byName["STAFF"]
	require.Equal(t, "VARCHAR2", findColumn(t, staff, "FIRST_NAME").BaseType)
	require.Equal(t, "TIMESTAMP", findColumn(t, staff, "LAST_UPDATE").BaseType)
	require.Equal(t, "NUMBER", findColumn(t, staff, "STAFF_ID").BaseType)
}

// TestForeignKey_CompositeOrdering_Oracle verifies that a composite FK
// preserves the declared column pairing across (Columns, RefColumns).
// Oracle's FK loader (all_cons_columns joined via constraint_name +
// position) is the only common-driver loader where a missing ORDER BY
// would non-deterministically scramble composite FKs. The parent PK
// uses (b, a) descending while the child FK uses (x, y) ascending so
// any loader bug that sorts either side independently — or pairs by
// name rather than by position — is caught.
func TestForeignKey_CompositeOrdering_Oracle(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.Ora) {
		t.Skip("Oracle Sakila source not configured")
	}
	src := th.Source(sakila.Ora)
	db := th.OpenDB(src)

	parent := stringz.UniqTableName("fk_comp_parent")
	child := stringz.UniqTableName("fk_comp_child")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+parent+" (a NUMBER NOT NULL, b NUMBER NOT NULL, PRIMARY KEY (b, a))")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(parent)) })
	_, err = db.ExecContext(th.Context,
		"CREATE TABLE "+child+" (x NUMBER NOT NULL, y NUMBER NOT NULL, "+
			"FOREIGN KEY (x, y) REFERENCES "+parent+" (b, a))")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(child)) })

	// Oracle stores unquoted identifiers upper-case; TableMetadata
	// looks them up by the stored form.
	md, err := th.Open(src).TableMetadata(th.Context, strings.ToUpper(child), driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotNil(t, md.FK)
	require.Len(t, md.FK.Outgoing, 1)
	fk := md.FK.Outgoing[0]
	require.Equal(t, strings.ToUpper(parent), fk.RefTable)
	require.Equal(t, upperAll([]string{"x", "y"}), fk.Columns)
	require.Equal(t, upperAll([]string{"b", "a"}), fk.RefColumns)
}

// TestForeignKey_OnDelete_Oracle pins that the loader populates
// OnDelete from all_constraints.delete_rule. Oracle exposes no
// equivalent for ON UPDATE referential actions, so OnUpdate must
// remain empty even when ON DELETE is set.
func TestForeignKey_OnDelete_Oracle(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.Ora) {
		t.Skip("Oracle Sakila source not configured")
	}
	src := th.Source(sakila.Ora)
	db := th.OpenDB(src)

	parent := stringz.UniqTableName("fk_act_parent")
	child := stringz.UniqTableName("fk_act_child")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+parent+" (id NUMBER NOT NULL PRIMARY KEY)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(parent)) })
	_, err = db.ExecContext(th.Context,
		"CREATE TABLE "+child+" (parent_id NUMBER, "+
			"FOREIGN KEY (parent_id) REFERENCES "+parent+" (id) ON DELETE CASCADE)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(child)) })

	md, err := th.Open(src).TableMetadata(th.Context, strings.ToUpper(child), driver.MetadataOpts{})
	require.NoError(t, err)
	require.Len(t, md.FK.Outgoing, 1)
	fk := md.FK.Outgoing[0]
	require.Equal(t, "CASCADE", fk.OnDelete)
	require.Empty(t, fk.OnUpdate,
		"Oracle exposes no ON UPDATE referential action; OnUpdate must stay empty")
}

// findColumn returns the named column (case-insensitive) from md, or fails.
func findColumn(t *testing.T, md *metadata.Table, name string) *metadata.Column {
	t.Helper()
	for _, c := range md.Columns {
		if strings.EqualFold(c.Name, name) {
			return c
		}
	}
	require.Failf(t, "column not found", "no column %q in table %q", name, md.Name)
	return nil
}

// TestInspectCheckConstraint_Oracle verifies real CHECK constraints are
// surfaced from USER_CONSTRAINTS while Oracle's auto-generated NOT NULL
// check constraints are filtered out.
func TestInspectCheckConstraint_Oracle(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.Ora) {
		t.Skip("Oracle Sakila source not configured")
	}
	src := th.Source(sakila.Ora)
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("chk")
	// age has a real CHECK; name is NOT NULL, which Oracle models as a
	// system-generated CHECK ("NAME" IS NOT NULL) that must NOT surface.
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+tbl+" ("+
			"id NUMBER NOT NULL PRIMARY KEY, "+
			"name VARCHAR2(50) NOT NULL, "+
			"age NUMBER CONSTRAINT "+tbl+"_age_ck CHECK (age >= 0))")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

	md, err := th.Open(src).TableMetadata(th.Context, strings.ToUpper(tbl), driver.MetadataOpts{})
	require.NoError(t, err)

	require.Len(t, md.CheckConstraints, 1,
		"exactly one real CHECK; NOT NULL system checks must be filtered")
	cc := md.CheckConstraints[0]
	require.Equal(t, strings.ToUpper(tbl), cc.Table)
	require.Contains(t, strings.ToUpper(cc.Clause), "AGE >= 0")
	for _, c := range md.CheckConstraints {
		require.NotContains(t, strings.ToUpper(c.Clause), "IS NOT NULL",
			"NOT NULL system checks must be filtered out")
	}
}

// TestInspectTrigger_Oracle pins trigger metadata parsed from USER_TRIGGERS:
// TRIGGER_TYPE→Timing, TRIGGERING_EVENT→Events, STATUS→Enabled, and the
// best-effort TRIGGER_BODY→Definition (a LONG column).
func TestInspectTrigger_Oracle(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.Ora) {
		t.Skip("Oracle Sakila source not configured")
	}
	src := th.Source(sakila.Ora)
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("trg_tbl")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+tbl+" (id NUMBER NOT NULL PRIMARY KEY, n NUMBER)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

	trg := strings.ToUpper(tbl) + "_TRG"
	_, err = db.ExecContext(th.Context,
		"CREATE OR REPLACE TRIGGER "+trg+" BEFORE INSERT OR UPDATE ON "+tbl+
			" FOR EACH ROW BEGIN NULL; END;")
	require.NoError(t, err)
	// The trigger drops with the table; no separate cleanup needed.

	md, err := th.Open(src).TableMetadata(th.Context, strings.ToUpper(tbl), driver.MetadataOpts{})
	require.NoError(t, err)

	require.Len(t, md.Triggers, 1)
	tr := md.Triggers[0]
	require.Equal(t, "BEFORE", tr.Timing)
	require.Equal(t, []string{"INSERT", "UPDATE"}, tr.Events)
	require.NotNil(t, tr.Enabled)
	require.True(t, *tr.Enabled)
	require.NotEmpty(t, tr.Definition, "TRIGGER_BODY (LONG) should be readable")
}

// TestInspectTriggerUpdateOf_Oracle verifies that a column-scoped update trigger
// ("BEFORE UPDATE OF col ...") produces Events containing plain "UPDATE" (not
// "UPDATE OF col"). On Oracle 23c USER_TRIGGERS.TRIGGERING_EVENT already strips
// the column qualifier and stores "INSERT OR UPDATE", so the normalization in
// getOracleTriggers is a defensive no-op here; the test acts as a regression
// guard for any Oracle version that might retain the qualifier.
func TestInspectTriggerUpdateOf_Oracle(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.Ora) {
		t.Skip("Oracle Sakila source not configured")
	}
	src := th.Source(sakila.Ora)
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("trg_upd_of")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+tbl+" (id NUMBER NOT NULL PRIMARY KEY, n NUMBER)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

	// Declare a column-scoped update trigger plus INSERT.
	// Oracle 23c stores TRIGGERING_EVENT as "INSERT OR UPDATE" (column qualifier
	// stripped); the normalization code handles any version that retains it.
	trg := strings.ToUpper(tbl) + "_TRG"
	_, err = db.ExecContext(th.Context,
		"CREATE OR REPLACE TRIGGER "+trg+
			" BEFORE UPDATE OF n OR INSERT ON "+tbl+
			" FOR EACH ROW BEGIN NULL; END;")
	require.NoError(t, err)
	// The trigger drops with the table; no separate cleanup needed.

	md, err := th.Open(src).TableMetadata(th.Context, strings.ToUpper(tbl), driver.MetadataOpts{})
	require.NoError(t, err)

	require.Len(t, md.Triggers, 1)
	tr := md.Triggers[0]
	require.Equal(t, "BEFORE", tr.Timing)
	// Events must be normalized: "UPDATE OF N" → "UPDATE", not the raw form.
	require.ElementsMatch(t, []string{"UPDATE", "INSERT"}, tr.Events)
}

// TestInspectViewInsteadOfTrigger_Oracle verifies that an INSTEAD OF trigger
// on a view is returned by the per-table inspect path (Grip.TableMetadata),
// matching the behavior of source-wide inspect.
func TestInspectViewInsteadOfTrigger_Oracle(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.Ora) {
		t.Skip("Oracle Sakila source not configured")
	}
	src := th.Source(sakila.Ora)
	db := th.OpenDB(src)

	baseTbl := strings.ToUpper(stringz.UniqTableName("viot_base"))
	viewName := strings.ToUpper(stringz.UniqTableName("viot_view"))
	trigName := viewName + "_TRG"

	// Register base-table cleanup FIRST (LIFO: view cleaned up before table).
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+baseTbl+" (id NUMBER NOT NULL PRIMARY KEY)")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(baseTbl)) })

	_, err = db.ExecContext(th.Context,
		"CREATE VIEW "+viewName+" AS SELECT id FROM "+baseTbl)
	require.NoError(t, err)
	// Register view cleanup SECOND (LIFO → runs before base-table cleanup).
	// Dropping the view automatically drops its INSTEAD OF triggers in Oracle,
	// but we drop explicitly for clarity.
	t.Cleanup(func() {
		_, _ = db.ExecContext(th.Context, "DROP VIEW "+viewName)
	})

	_, err = db.ExecContext(th.Context,
		"CREATE TRIGGER "+trigName+" INSTEAD OF INSERT ON "+viewName+
			" FOR EACH ROW BEGIN NULL; END;")
	require.NoError(t, err)
	// INSTEAD OF triggers are dropped with the view; no separate DROP needed.

	md, err := th.Open(src).TableMetadata(th.Context, viewName, driver.MetadataOpts{})
	require.NoError(t, err)
	require.Equal(t, sqlz.TableTypeView, md.TableType)
	require.NotEmpty(t, md.Triggers,
		"INSTEAD OF trigger must appear in per-table view inspect")

	var found *metadata.Trigger
	for _, tr := range md.Triggers {
		if tr.Name == trigName {
			found = tr
			break
		}
	}
	require.NotNil(t, found, "trigger %q not found in view Triggers", trigName)
	require.Equal(t, "INSTEAD OF", found.Timing)
	require.Contains(t, found.Events, "INSERT")
}

// TestInspectViewDefinition_Oracle pins that a view's defining SQL
// (USER_VIEWS.TEXT, a LONG column) is captured into ViewDefinition.
func TestInspectViewDefinition_Oracle(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.Ora) {
		t.Skip("Oracle Sakila source not configured")
	}
	src := th.Source(sakila.Ora)
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("vdef_base")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+tbl+" (id NUMBER NOT NULL PRIMARY KEY, name VARCHAR2(50))")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

	vw := strings.ToUpper(stringz.UniqTableName("vdef_view"))
	_, err = db.ExecContext(th.Context,
		"CREATE VIEW "+vw+" AS SELECT id, name FROM "+tbl+" WHERE id > 0")
	require.NoError(t, err)
	// View cleanup registered AFTER base-table cleanup so LIFO drops the
	// view first (th.DropTable does not drop views).
	t.Cleanup(func() { _, _ = db.ExecContext(th.Context, "DROP VIEW "+vw) })

	md, err := th.Open(src).TableMetadata(th.Context, vw, driver.MetadataOpts{})
	require.NoError(t, err)
	require.Equal(t, sqlz.TableTypeView, md.TableType)
	require.NotEmpty(t, md.ViewDefinition, "USER_VIEWS.TEXT (LONG) should be readable")
	require.Contains(t, strings.ToUpper(md.ViewDefinition), "SELECT")
}

// TestInspectMaterializedViewType_Oracle pins that a materialized view is
// classified with the canonical TableTypeMaterializedView (not Table),
// retains DBTableType "MATERIALIZED VIEW", and carries its defining query
// (USER_MVIEWS.QUERY, a LONG column) in ViewDefinition.
func TestInspectMaterializedViewType_Oracle(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.Ora) {
		t.Skip("Oracle Sakila source not configured")
	}
	src := th.Source(sakila.Ora)
	db := th.OpenDB(src)

	tbl := stringz.UniqTableName("mv_base")
	_, err := db.ExecContext(th.Context,
		"CREATE TABLE "+tbl+" (id NUMBER NOT NULL PRIMARY KEY, name VARCHAR2(50))")
	require.NoError(t, err)
	t.Cleanup(func() { th.DropTable(src, tablefq.New(tbl)) })

	mv := strings.ToUpper(stringz.UniqTableName("mv_view"))
	_, err = db.ExecContext(th.Context,
		"CREATE MATERIALIZED VIEW "+mv+" AS SELECT id, name FROM "+tbl)
	require.NoError(t, err)
	// Matview cleanup registered AFTER base-table cleanup so LIFO drops the
	// matview first (th.DropTable does not drop materialized views).
	t.Cleanup(func() { _, _ = db.ExecContext(th.Context, "DROP MATERIALIZED VIEW "+mv) })

	md, err := th.Open(src).TableMetadata(th.Context, mv, driver.MetadataOpts{})
	require.NoError(t, err)
	require.Equal(t, sqlz.TableTypeMaterializedView, md.TableType,
		"materialized view must use the canonical materialized_view type")
	require.Equal(t, "MATERIALIZED VIEW", md.DBTableType)
	require.NotEmpty(t, md.ViewDefinition, "USER_MVIEWS.QUERY (LONG) should be readable")
}

// TestGrip_SourceMetadata_OracleViewsAndCounts verifies that SourceMetadata
// counts the Sakila views and lists them in Tables with the view table type.
func TestGrip_SourceMetadata_OracleViewsAndCounts(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.Ora) {
		t.Skip("Oracle Sakila source not configured")
	}
	src := th.Source(sakila.Ora)

	md, err := th.Open(src).SourceMetadata(th.Context, false, driver.MetadataOpts{})
	require.NoError(t, err)
	require.NotNil(t, md)

	// The SAKILA Oracle image now carries all 7 views: actor_info and
	// nicer_but_slower_film_list are ported via LISTAGG. See sakiladb/oracle
	// schema notes. Oracle stores unquoted identifiers as upper, so look up by
	// uppercase.
	wantViews := make([]string, 0, len(sakila.AllViews()))
	for _, name := range sakila.AllViews() {
		name = strings.ToUpper(name)
		wantViews = append(wantViews, name)

		view := md.Table(name)
		require.NotNil(t, view, "view %s should appear in SourceMetadata.Tables", name)
		require.Equal(t, sqlz.TableTypeView, view.TableType, name)
		require.Equal(t, "VIEW", view.DBTableType, name)
	}

	// Other tests in this package create transient views and materialized
	// views in the shared SAKILA schema, named by stringz.UniqTableName, and
	// they run in parallel with this one. md.ViewCount includes whichever of
	// them existed when the metadata was read, so it varies from run to run,
	// and can't be compared with a fixed number (gh1452). Instead, the
	// view-typed entries in md.Tables, less the transient ones, must be
	// exactly the Sakila views: a missing or extra permanent view still fails.
	var gotViews []string
	var allViews int64
	for _, tbl := range md.Tables {
		switch tbl.TableType {
		case sqlz.TableTypeView, sqlz.TableTypeMaterializedView:
			allViews++
			if !stringz.HasUniqTableNameSuffix(tbl.Name) {
				gotViews = append(gotViews, tbl.Name)
			}
		}
	}
	require.ElementsMatch(t, wantViews, gotViews)

	// The counts are computed from md.Tables, so these stay exact whatever
	// else exists in the schema: ViewCount must match the unfiltered
	// view-typed entries, and the two counts must cover every entry.
	require.Equal(t, allViews, md.ViewCount)
	require.Equal(t, md.TableCount+md.ViewCount, int64(len(md.Tables)))
}

// TestSQLDriver_Oracle_TableExists_Objects verifies that TableExists reports
// true for the name of a view or a synonym, and false for a public synonym, or a
// name that doesn't exist.
func TestSQLDriver_Oracle_TableExists_Objects(t *testing.T) {
	tu.SkipShort(t, true)
	t.Parallel()

	th := testh.New(t)
	if !th.SourceConfigured(sakila.Ora) {
		t.Skip("Oracle Sakila source not configured")
	}
	grip := th.Open(th.Source(sakila.Ora))
	db, err := grip.DB(th.Context)
	require.NoError(t, err)
	drvr := grip.SQLDriver()

	ok, err := drvr.TableExists(th.Context, db, sakila.ViewFilmList)
	require.NoError(t, err)
	require.True(t, ok, "TableExists should be true for a view name")

	ok, err = drvr.TableExists(th.Context, db, "not_a_real_table_name_xyz999")
	require.NoError(t, err)
	require.False(t, ok)

	syn := stringz.UniqTableName("synonym")
	th.ExecSQL(th.Source(sakila.Ora), "CREATE SYNONYM "+syn+" FOR "+sakila.TblActor)
	t.Cleanup(func() { th.ExecSQL(th.Source(sakila.Ora), "DROP SYNONYM "+syn) })
	ok, err = drvr.TableExists(th.Context, db, syn)
	require.NoError(t, err)
	require.True(t, ok, "TableExists should be true for a synonym")

	ok, err = drvr.TableExists(th.Context, db, "all_tables")
	require.NoError(t, err)
	require.False(t, ok, "TableExists should be false for a public synonym")
}
