package duckdb

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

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

// Holds implements driver.ScratchEngine. A column of kind.Unknown, which holds
// text, holds a number or a bool as its text. See CreateCopyTable.
func (ScratchEngine) Holds(knd kind.Kind, val any) bool {
	switch val := val.(type) {
	case nil:
		return true
	case decimal.Decimal:
		return ingestDecimal.Holds(val.String())
	case time.Time:
		return holdsTime(knd, val)
	case string:
		switch knd { //nolint:exhaustive // The others hold any string that sq gives them.
		case kind.Time:
			t, err := time.Parse(time.TimeOnly, val)
			return err == nil && holdsTime(knd, t)
		case kind.UUID:
			// DuckDB returns a UUID in its canonical form.
			canonical, err := uuidz.Canonical(val)
			return err == nil && canonical == val
		default:
			return true
		}
	case []byte:
		// A text column would hold another form of the bytes.
		return knd == kind.Bytes
	default:
		return true
	}
}

// holdsTime returns true if a column of kind knd holds t without changing it.
func holdsTime(knd kind.Kind, t time.Time) bool {
	t = t.UTC()  // As DuckDB stores it.
	switch knd { //nolint:exhaustive // The others aren't for times.
	case kind.Date:
		// A DATE has no time of day.
		return holdsYear(t) && t.Equal(t.Truncate(24*time.Hour))
	case kind.Datetime:
		return holdsYear(t) && t.Nanosecond()%1000 == 0
	case kind.Time:
		return t.Nanosecond()%1000 == 0
	default:
		return false
	}
}

// holdsYear returns true if t's year is one that duckdb-go accepts for a DATE or
// a TIMESTAMP.
func holdsYear(t time.Time) bool {
	return t.Year() >= -290307 && t.Year() <= 294246
}

// ChecksCopies implements driver.ScratchEngine.
func (ScratchEngine) ChecksCopies() bool { return true }
