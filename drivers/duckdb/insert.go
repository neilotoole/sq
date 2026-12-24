package duckdb

import (
	"context"
	"database/sql"
	"math/big"
	"regexp"
	"strconv"

	duckdbdriver "github.com/duckdb/duckdb-go/v2"
	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/libsq/core/record"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
)

// getTableRecordMeta returns the record.Meta for the given columns of a table.
func (d *driveri) getTableRecordMeta(ctx context.Context, db sqlz.DB, tblName string, colNames []string) (
	record.Meta, error,
) {
	colTypes, err := d.TableColumnTypes(ctx, db, tblName, colNames)
	if err != nil {
		return nil, err
	}

	destCols, _, err := d.RecordMeta(ctx, colTypes, nil)
	if err != nil {
		return nil, err
	}

	return destCols, nil
}

// newInsertMungeFunc returns a driver.InsertMungeFunc that applies
// driver.DefaultInsertMungeFunc, and then converts each decimal.Decimal for a
// DECIMAL column to DuckDB's own type.
//
// Otherwise database/sql passes the decimal as text. That gives the same
// result, but a parameter whose type differs from its column makes the whole
// statement several times slower (gh2230).
func newInsertMungeFunc(destTbl string, destMeta record.Meta) driver.InsertMungeFunc {
	defaultMunge := driver.DefaultInsertMungeFunc(destTbl, destMeta, nil)

	decTypes := map[int]decimalType{}
	for i, fm := range destMeta {
		if typ, ok := parseDecimalType(fm.DatabaseTypeName()); ok {
			decTypes[i] = typ
		}
	}

	return func(rec record.Record) error {
		if err := defaultMunge(rec); err != nil {
			return err
		}

		for i, typ := range decTypes {
			if d, ok := rec[i].(decimal.Decimal); ok {
				if v, ok := typ.convert(d); ok {
					rec[i] = v
				}
			}
		}
		return nil
	}
}

// decimalType is a DECIMAL(width,scale) column type.
type decimalType struct {
	width uint8
	scale uint8
}

// decimalTypeRe matches only a plain DECIMAL type, and not a nested type that
// contains one, such as DECIMAL(5,2)[].
var decimalTypeRe = regexp.MustCompile(`^DECIMAL\((\d+),(\d+)\)$`)

// parseDecimalType parses a type name such as "DECIMAL(38,9)". It returns
// false if the name isn't that of a DECIMAL type. The type name is the only
// source of the width and scale: duckdb-go's rows don't implement
// driver.RowsColumnTypePrecisionScale.
func parseDecimalType(dbTypeName string) (typ decimalType, ok bool) {
	m := decimalTypeRe.FindStringSubmatch(dbTypeName)
	if m == nil {
		return decimalType{}, false
	}
	width, err := strconv.ParseUint(m[1], 10, 8)
	if err != nil {
		return decimalType{}, false
	}
	scale, err := strconv.ParseUint(m[2], 10, 8)
	if err != nil {
		return decimalType{}, false
	}
	return decimalType{width: uint8(width), scale: uint8(scale)}, true
}

// convert returns d as a DuckDB decimal of type t. It returns false if t
// can't hold d exactly: then the caller should pass d as is, so that DuckDB
// rounds it or returns an error.
func (t decimalType) convert(d decimal.Decimal) (duckdbdriver.Decimal, bool) {
	v := duckdbdriver.Decimal{Width: t.width, Scale: t.scale}
	if d.IsZero() {
		v.Value = new(big.Int)
		return v, true
	}

	// Check the number of integer digits before scaling d, which could
	// otherwise expand a huge exponent. The count is negative for a value
	// such as 0.001.
	if int64(d.NumDigits())+int64(d.Exponent()) > int64(t.width)-int64(t.scale) {
		return duckdbdriver.Decimal{}, false
	}

	unscaled := d.Shift(int32(t.scale))
	if !unscaled.IsInteger() {
		return duckdbdriver.Decimal{}, false
	}
	v.Value = unscaled.BigInt()
	return v, true
}

// newStmtExecFunc returns a driver.StmtExecFunc that executes stmt and returns
// the number of rows affected.
func newStmtExecFunc(stmt *sql.Stmt) driver.StmtExecFunc {
	return func(ctx context.Context, args ...any) (int64, error) {
		res, err := stmt.ExecContext(ctx, args...)
		if err != nil {
			return 0, errw(err)
		}
		affected, err := res.RowsAffected()
		return affected, errw(err)
	}
}

// PrepareInsertStmt implements driver.SQLDriver.
func (d *driveri) PrepareInsertStmt(ctx context.Context, db sqlz.DB, destTbl string, destColNames []string,
	numRows int,
) (*driver.StmtExecer, error) {
	destColsMeta, err := d.getTableRecordMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	stmt, err := driver.PrepareInsertStmt(ctx, d, db, destTbl, destColsMeta.Names(), numRows)
	if err != nil {
		return nil, err
	}

	execer := driver.NewStmtExecer(stmt, newInsertMungeFunc(destTbl, destColsMeta),
		newStmtExecFunc(stmt), destColsMeta)
	return execer, nil
}

// NewBatchInsert implements driver.SQLDriver. DuckDB supports the standard
// multi-row INSERT syntax, so we delegate to driver.DefaultNewBatchInsert.
func (d *driveri) NewBatchInsert(ctx context.Context, msg string, db sqlz.DB,
	_ *source.Source, destTbl string, destColNames []string,
) (*driver.BatchInsert, error) {
	return driver.DefaultNewBatchInsert(ctx, msg, d, db, destTbl, destColNames)
}

// PrepareUpdateStmt implements driver.SQLDriver.
func (d *driveri) PrepareUpdateStmt(ctx context.Context, db sqlz.DB, destTbl string,
	destColNames []string, where string,
) (*driver.StmtExecer, error) {
	destColsMeta, err := d.getTableRecordMeta(ctx, db, destTbl, destColNames)
	if err != nil {
		return nil, err
	}

	query, err := buildUpdateStmt(destTbl, destColNames, where)
	if err != nil {
		return nil, err
	}

	stmt, err := db.PrepareContext(ctx, query)
	if err != nil {
		return nil, errw(err)
	}

	execer := driver.NewStmtExecer(stmt, newInsertMungeFunc(destTbl, destColsMeta),
		newStmtExecFunc(stmt), destColsMeta)
	return execer, nil
}
