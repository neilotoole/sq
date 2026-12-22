package databricks

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
)

func TestDBTypeForKind(t *testing.T) {
	want := map[kind.Kind]string{
		kind.Unknown:  "STRING",
		kind.Null:     "STRING",
		kind.Text:     "STRING",
		kind.Int:      "BIGINT",
		kind.Float:    "DOUBLE",
		kind.Decimal:  "DECIMAL(38,9)",
		kind.Bool:     "BOOLEAN",
		kind.Bytes:    "BINARY",
		kind.Datetime: "TIMESTAMP_NTZ",
		kind.Date:     "DATE",
		kind.Time:     "TIME",
		kind.UUID:     "STRING",
	}
	for knd, typ := range want {
		require.Equal(t, typ, dbTypeForKind(knd), knd.String())
	}
	require.Len(t, want, int(kind.UUID)+1, "every kind is covered")
}

func TestCreateTableSQL(t *testing.T) {
	testCases := []struct {
		name string
		tbl  *schema.Table
		want string
	}{
		{
			name: "no_pk",
			tbl: &schema.Table{Name: "t", Cols: []*schema.Column{
				{Name: "a", Kind: kind.Int},
				{Name: "b", Kind: kind.Text, NotNull: true},
			}},
			want: "CREATE TABLE `t` (`a` BIGINT, `b` STRING NOT NULL)",
		},
		{
			name: "pk",
			tbl: &schema.Table{Name: "t", PKColName: "id", Cols: []*schema.Column{
				{Name: "id", Kind: kind.Int, NotNull: true},
				{Name: "b", Kind: kind.Datetime},
			}},
			want: "CREATE TABLE `t` (`id` BIGINT NOT NULL, `b` TIMESTAMP_NTZ, PRIMARY KEY (`id`))",
		},
		{
			name: "defaults_ignored",
			tbl: &schema.Table{Name: "t", Cols: []*schema.Column{
				{Name: "a", Kind: kind.Decimal, NotNull: true, HasDefault: true},
				{Name: "b", Kind: kind.Bool, HasDefault: true},
			}},
			want: "CREATE TABLE `t` (`a` DECIMAL(38,9) NOT NULL, `b` BOOLEAN)",
		},
		{
			name: "quoted_names",
			tbl: &schema.Table{Name: "my`tbl", PKColName: "a b", Cols: []*schema.Column{
				{Name: "a b", Kind: kind.Bytes},
			}},
			want: "CREATE TABLE `my``tbl` (`a b` BINARY, PRIMARY KEY (`a b`))",
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := createTableSQL(tc.tbl)
			require.Equal(t, tc.want, got)
			upper := strings.ToUpper(got)
			require.NotContains(t, upper, "DEFAULT")
			require.NotContains(t, upper, "TBLPROPERTIES")
		})
	}
}

// fakeExecDB is a sqlz.DB whose ExecContext records each statement and the
// state of its context, and returns the error that errFor gives. Its other
// methods panic.
type fakeExecDB struct {
	sqlz.DB
	errFor func(query string) error
	stmts  []string
	ctxErr []error
}

func (db *fakeExecDB) ExecContext(ctx context.Context, query string, _ ...any) (sql.Result, error) {
	db.stmts = append(db.stmts, query)
	db.ctxErr = append(db.ctxErr, ctx.Err())
	if err := db.errFor(query); err != nil {
		return nil, err
	}
	return fakeResult(3), nil
}

// fakeResult is a sql.Result reporting its value as rows affected.
type fakeResult int64

func (r fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResult) RowsAffected() (int64, error) { return int64(r), nil }

func TestCopyTable_Statements(t *testing.T) {
	from := tablefq.T{Schema: "s", Table: "src"}
	to := tablefq.New("dst")
	d := &driveri{}

	db := &fakeExecDB{errFor: func(string) error { return nil }}
	n, err := d.CopyTable(context.Background(), db, from, to, true)
	require.NoError(t, err)
	require.Equal(t, int64(3), n)
	require.Equal(t, []string{
		"CREATE TABLE `dst` LIKE `s`.`src`",
		"INSERT INTO `dst` SELECT * FROM `s`.`src`",
	}, db.stmts)

	db = &fakeExecDB{errFor: func(string) error { return nil }}
	n, err = d.CopyTable(context.Background(), db, from, to, false)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Equal(t, []string{"CREATE TABLE `dst` LIKE `s`.`src`"}, db.stmts)
}

// TestCopyTable_InsertFails checks that when the INSERT fails, CopyTable
// drops the table it created, with a context that isn't canceled even when
// the caller's is, and that a cleanup failure is joined to the error.
func TestCopyTable_InsertFails(t *testing.T) {
	from, to := tablefq.New("src"), tablefq.New("dst")
	d := &driveri{}
	errInsert := errors.New("insert failed")
	errDrop := errors.New("drop failed")

	ctx, cancel := context.WithCancel(context.Background())
	db := &fakeExecDB{errFor: func(q string) error {
		if strings.HasPrefix(q, "INSERT") {
			cancel()
			return errInsert
		}
		return nil
	}}
	_, err := d.CopyTable(ctx, db, from, to, true)
	require.ErrorIs(t, err, errInsert)
	require.Equal(t, []string{
		"CREATE TABLE `dst` LIKE `src`",
		"INSERT INTO `dst` SELECT * FROM `src`",
		"DROP TABLE IF EXISTS `dst`",
	}, db.stmts)
	require.NoError(t, db.ctxErr[2], "the cleanup context isn't canceled")

	db = &fakeExecDB{errFor: func(q string) error {
		switch {
		case strings.HasPrefix(q, "INSERT"):
			return errInsert
		case strings.HasPrefix(q, "DROP"):
			return errDrop
		default:
			return nil
		}
	}}
	_, err = d.CopyTable(context.Background(), db, from, to, true)
	require.ErrorIs(t, err, errInsert)
	require.ErrorIs(t, err, errDrop)
}

// TestCopyTable_CreateFails checks that when CREATE TABLE LIKE fails,
// CopyTable drops nothing. If the server rejected the statement, it created
// nothing. Otherwise (a cancellation, or a failure with no server verdict),
// the error says that the table may have been created.
func TestCopyTable_CreateFails(t *testing.T) {
	const mayHave = "the table may have been created by this command"
	testCases := []struct {
		name        string
		err         error
		wantMayHave bool
	}{
		{name: "rejected", err: &fakeExecError{msg: failedStateMsg, sqlState: "42P07"}},
		{name: "canceled", err: context.Canceled, wantMayHave: true},
		{name: "unknown", err: errors.New("connection reset"), wantMayHave: true},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			db := &fakeExecDB{errFor: func(q string) error {
				if strings.HasPrefix(q, "CREATE") {
					return tc.err
				}
				return nil
			}}
			_, err := (&driveri{}).CopyTable(context.Background(), db, tablefq.New("src"), tablefq.New("dst"), true)
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, []string{"CREATE TABLE `dst` LIKE `src`"}, db.stmts, "nothing is dropped")
			if tc.wantMayHave {
				require.Contains(t, err.Error(), "create table dst: "+mayHave)
			} else {
				require.NotContains(t, err.Error(), mayHave)
			}
		})
	}
}

func TestDDLStatements(t *testing.T) {
	ctx := context.Background()
	d := &driveri{}
	db := &fakeExecDB{errFor: func(string) error { return nil }}

	require.NoError(t, d.DropTable(ctx, db, tablefq.New("t"), true))
	require.NoError(t, d.DropTable(ctx, db, tablefq.T{Schema: "s", Table: "t"}, false))
	require.NoError(t, d.CreateSchema(ctx, db, "s"))
	require.NoError(t, d.DropSchema(ctx, db, "s"))
	require.NoError(t, d.AlterTableRename(ctx, db, "t", "t2"))
	require.NoError(t, d.AlterTableAddColumn(ctx, db, "t", "c", kind.Datetime))
	require.NoError(t, d.AlterTableRenameColumn(ctx, db, "t", "c", "c2"))
	require.NoError(t, d.CreateTable(ctx, db, schema.NewTable("t", []string{"a"}, []kind.Kind{kind.Float})))
	require.Equal(t, []string{
		"DROP TABLE IF EXISTS `t`",
		"DROP TABLE `s`.`t`",
		"CREATE SCHEMA `s`",
		"DROP SCHEMA `s` CASCADE",
		"ALTER TABLE `t` RENAME TO `t2`",
		"ALTER TABLE `t` ADD COLUMN `c` TIMESTAMP_NTZ",
		"ALTER TABLE `t` RENAME COLUMN `c` TO `c2`",
		"CREATE TABLE `t` (`a` DOUBLE)",
	}, db.stmts)

	err := d.AlterTableColumnKinds(ctx, db, "t", []string{"a"}, []kind.Kind{kind.Int})
	require.ErrorIs(t, err, errors.ErrUnsupported)
	var fe *driver.FeatureUnavailableError
	require.ErrorAs(t, err, &fe)
	require.Equal(t, driver.ReasonDriver, fe.Reason)
	require.Equal(t, Type, fe.Driver)
	require.Equal(t, "alter column kinds", fe.Feature)
	require.NoError(t, fe.Err)
}
