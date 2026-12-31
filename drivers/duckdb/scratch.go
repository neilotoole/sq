package duckdb

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/core/uuidz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

var _ driver.ScratchEngine = ScratchEngine{}

// ScratchEngine implements driver.ScratchEngine. It's used to execute a query
// that no single source can if driver.OptJoinEngine is driver.JoinEngineDuckDB.
type ScratchEngine struct{}

// NewSource implements driver.ScratchEngine. The fpath arg must be an absolute
// path.
func (ScratchEngine) NewSource(_ context.Context, fpath string) (src *source.Source, clnup func() error, err error) {
	src = &source.Source{
		Handle: source.ScratchHandle,
		// The path isn't a template, even if it looks like it has a placeholder.
		Location: location.ParseLiteral(drivertype.DuckDB, Prefix+filepath.ToSlash(fpath)),
	}

	clnup = func() error {
		// DuckDB deletes its write-ahead log on a clean close.
		var errs []error
		for _, name := range []string{fpath, fpath + ".wal"} {
			if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		return errz.Err(errors.Join(errs...))
	}
	return src, clnup, nil
}

// QueryDriver implements driver.ScratchEngine. Two of DuckDB's defaults would
// give a query other results than on SQLite, the default engine: see
// scratchInitStmt and likeOperand.
func (ScratchEngine) QueryDriver(drvr driver.SQLDriver) driver.SQLDriver {
	d, ok := drvr.(*driveri)
	if !ok {
		return drvr
	}
	return &driveri{log: d.log, isScratch: true}
}

// scratchInitStmt makes a null sort as the lowest value, so it's first in
// ascending order, and last in descending order. DuckDB's own default is always
// last. It applies to the ORDER BY of a window, such as that of rownum(), too.
const scratchInitStmt = "SET default_null_order = 'nulls_first_on_asc_last_on_desc'"

// likeOperand returns the text of the column colSQL: see
// render.Renderer.LikeOperand. DuckDB's LIKE accepts only text. A decimal's text
// has as many decimal places as its type, which is nine for a copied column, so
// the zeros at the end are removed, as they are in sq's output. DuckDB knows the
// type when it plans the query, so for a column that's text, it uses the column
// as it is.
func likeOperand(colSQL string) string {
	text := "CAST(" + colSQL + " AS VARCHAR)"
	return "CASE WHEN typeof(" + colSQL + ") LIKE 'DECIMAL%' THEN regexp_replace(" + text +
		`, '(\.[0-9]*[1-9])0+$|\.0+$', '\1') ELSE ` + text + " END"
}

// CreateCopyTable implements driver.ScratchEngine. DuckDB has no column that
// holds values of any type, so a column of kind.Unknown holds text.
func (ScratchEngine) CreateCopyTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error {
	_, err := db.ExecContext(ctx, buildCreateTableStmt(tablefq.New(tblDef.Name), tblDef))
	return errw(err)
}

// Literal implements driver.ScratchEngine.
func (ScratchEngine) Literal(val any) (lit string, ok bool) {
	switch val := val.(type) {
	case string:
		return stringz.SingleQuote(val), true
	case bool:
		return strconv.FormatBool(val), true
	case time.Time:
		if !holdsYear(val.UTC()) {
			return "", false // A DATE has more years than a TIMESTAMP.
		}
		// A TIMESTAMP column holds the time in UTC.
		return "TIMESTAMP " + stringz.SingleQuote(val.UTC().Format("2006-01-02 15:04:05.999999")), true
	case int64:
		return strconv.FormatInt(val, 10), true
	case float64:
		// Without the cast, DuckDB would read a number as a DECIMAL. It reads
		// "+Inf", "-Inf" and "NaN" as the values that they name.
		return stringz.SingleQuote(strconv.FormatFloat(val, 'g', -1, 64)) + "::DOUBLE", true
	case decimal.Decimal:
		return val.String(), true
	case []byte:
		var sb strings.Builder
		for _, b := range val {
			fmt.Fprintf(&sb, `\x%02X`, b)
		}
		return "'" + sb.String() + "'::BLOB", true
	default:
		return "", false
	}
}

// Holds implements driver.ScratchEngine. It returns true only for a value whose
// type sq knows that the column holds, because DuckDB, or sq when it writes the
// value, could otherwise convert it to another one. For example, DuckDB ignores
// the offset of the text "2024-01-02 03:04:05+05" in a TIMESTAMP column.
//
// See dbTypeNameFromKind for the type of the column. That of kind.Unknown holds
// text: see CreateCopyTable.
func (ScratchEngine) Holds(knd kind.Kind, val any) bool {
	if val == nil {
		return true
	}
	switch knd {
	case kind.Text, kind.Unknown, kind.Null:
		return holdsText(val)
	case kind.Bool:
		_, ok := val.(bool)
		return ok
	case kind.Int:
		_, ok := val.(int64)
		return ok
	case kind.Float:
		return holdsFloat(val)
	case kind.Decimal:
		return holdsDecimal(val)
	case kind.Bytes:
		_, ok := val.([]byte)
		return ok
	case kind.UUID:
		// DuckDB returns a UUID in its canonical form.
		s, ok := val.(string)
		if !ok {
			return false
		}
		canonical, err := uuidz.Canonical(s)
		return err == nil && canonical == s
	case kind.Date:
		t, ok := val.(time.Time)
		return ok && holdsDate(t)
	case kind.Datetime:
		t, ok := val.(time.Time)
		return ok && holdsYear(t.UTC()) && isMicros(t)
	case kind.Time:
		return holdsTime(val)
	default:
		return false
	}
}

// holdsText returns true if a VARCHAR column holds val, or its text if val is a
// number or a bool. It can't hold text that isn't UTF-8.
func holdsText(val any) bool {
	switch val := val.(type) {
	case string:
		return utf8.ValidString(val)
	case int64, float64, bool, decimal.Decimal:
		return true
	default:
		// The text of the others has more than one form.
		return false
	}
}

// holdsFloat returns true if a DOUBLE column holds val.
func holdsFloat(val any) bool {
	switch val := val.(type) {
	case float64:
		return true
	case int64:
		const maxExact = 1 << 53 // A float64 has each integer up to this one.
		return val >= -maxExact && val <= maxExact
	default:
		return false
	}
}

// holdsDecimal returns true if a DECIMAL column holds val. Some drivers return a
// decimal as text, such as ClickHouse's.
func holdsDecimal(val any) bool {
	switch val := val.(type) {
	case decimal.Decimal:
		return ingestDecimal.Holds(val.String())
	case int64:
		return true
	case string:
		return plainDecimalRe.MatchString(val) && ingestDecimal.Holds(val)
	default:
		return false
	}
}

// plainDecimalRe matches a decimal number without an exponent.
var plainDecimalRe = regexp.MustCompile(`^[+-]?[0-9]+(\.[0-9]+)?$`)

// minDate and maxDate are the first and last DATE that duckdb-go accepts.
var (
	minDate = time.Date(-5877641, time.June, 25, 0, 0, 0, 0, time.UTC)
	maxDate = time.Date(5881580, time.July, 10, 0, 0, 0, 0, time.UTC)
)

// holdsDate returns true if a DATE column holds t. It holds the date in t's own
// time zone, and no time of day.
func holdsDate(t time.Time) bool {
	date := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0 &&
		!date.Before(minDate) && !date.After(maxDate)
}

// holdsTime returns true if a TIME column holds val, a time or text. The column
// has no UTC offset, so it can't hold a TIMETZ that has one.
//
// DuckDB has the time 24:00:00, but sq can neither write it as a time.Time nor
// show it: it would be 00:00:00.
func holdsTime(val any) bool {
	switch val := val.(type) {
	case time.Time:
		_, offset := val.Zone()
		return offset == 0 && isMicros(val) && !val.Equal(endOfDay)
	case string:
		// Go also accepts a single-digit hour, and a comma before the fraction.
		if len(val) < len(time.TimeOnly) || val[2] != ':' || strings.Contains(val, ",") {
			return false
		}
		t, err := time.Parse(time.TimeOnly, val)
		return err == nil && isMicros(t)
	default:
		return false
	}
}

// endOfDay is what duckdb-go returns for the TIME 24:00:00.
var endOfDay = time.Date(1, time.January, 2, 0, 0, 0, 0, time.UTC)

// isMicros returns true if t has no fraction of a microsecond, which DuckDB's
// TIME and TIMESTAMP don't store.
func isMicros(t time.Time) bool { return t.Nanosecond()%1000 == 0 }

// holdsYear returns true if t's year is one that duckdb-go accepts for a
// TIMESTAMP.
func holdsYear(t time.Time) bool {
	return t.Year() >= -290307 && t.Year() <= 294246
}

// ChecksCopies implements driver.ScratchEngine.
func (ScratchEngine) ChecksCopies() bool { return true }
