package sqlite3

import (
	"context"
	"encoding/hex"
	"math"
	"os"
	"strconv"
	"time"

	"github.com/shopspring/decimal"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/schema"
	"github.com/neilotoole/sq/libsq/core/sqlz"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/libsq/core/tablefq"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// scratchConnParams is the "?key=val&..." connection-string suffix appended
// to scratch (disposable) SQLite DB locations: the ingest cache DB for
// document sources (CSV, Excel, JSON, etc.), join work DBs, and ephemeral
// DBs. These DBs are never authoritative: each is rebuilt from its source if
// it is missing, stale, or corrupt, so durability buys nothing.
//
// synchronous=OFF + journal_mode=MEMORY drops the per-write fsync that
// otherwise dominates large ingests: with SQLite's defaults (synchronous=FULL,
// rollback journal) every autocommit INSERT performs a full fsync. On a slow
// filesystem that cost is brutal (gh #866: a 5,462-row JSONL ingest took ~408s
// on Windows vs ~12s on Linux/macOS, one fsync per row). MEMORY is chosen over
// WAL because the latter leaves -wal/-shm sidecar files that the scratch
// cleanup would have to track, whereas an in-memory journal needs no on-disk
// state. The only durability downside, a torn DB after a hard crash or power
// loss, is self-healing: the cache is regenerated from source on next use.
//
// An in-memory rollback journal can in principle grow large enough to OOM,
// but not for the ingest workload: ingest always targets a freshly-created
// (empty) cache DB and the document drivers build no secondary indexes, so
// inserts only append to the table's rowid b-tree. SQLite does not journal
// pages allocated beyond the database's size at transaction start (rollback
// just truncates), so the in-memory journal holds only the constant handful
// of pre-existing pages that get modified, regardless of row count. CAVEAT:
// if a future change maintains a secondary index (or otherwise rewrites many
// pre-existing pages) inside a single ingest transaction, the in-memory
// journal would grow with the data and this choice should be revisited (e.g.
// switch to synchronous=NORMAL + journal_mode=WAL, whose journal is on disk).
//
// See gh #868.
const scratchConnParams = "?_synchronous=OFF&_journal_mode=MEMORY"

var _ driver.ScratchEngine = ScratchEngine{}

// ScratchEngine implements driver.ScratchEngine. It's the default engine.
type ScratchEngine struct{}

// NewSource implements driver.ScratchEngine. The fpath arg must be an absolute
// path, typically in the user cache dir.
func (ScratchEngine) NewSource(ctx context.Context, fpath string) (src *source.Source, clnup func() error, err error) {
	log := lg.FromContext(ctx)
	src = &source.Source{
		Handle: source.ScratchHandle,
		// The path isn't a template, even if it looks like it has a placeholder.
		Location: location.ParseLiteral(drivertype.SQLite, Prefix+fpath+scratchConnParams),
	}

	clnup = func() error {
		// SQLite's rollback journal for "<fpath>" is the sibling file
		// "<fpath>-journal", not a "<fpath>/.db-journal" child path. Under
		// scratchConnParams' journal_mode=MEMORY no on-disk journal is
		// normally created, but remove a stale one defensively (e.g. left by
		// an earlier abnormal exit before this DB's mode was applied).
		if journal := fpath + "-journal"; ioz.FileAccessible(journal) {
			lg.WarnIfError(log, "Delete sqlite3 db journal file", os.Remove(journal))
		}

		log.Debug("Delete sqlite3 scratchdb file", lga.Src, src, lga.Path, fpath)
		if err := os.Remove(fpath); err != nil {
			log.Warn("Delete sqlite3 scratchdb file", lga.Err, err)
			return errz.Err(err)
		}

		return nil
	}

	return src, clnup, nil
}

// QueryDriver implements driver.ScratchEngine.
func (ScratchEngine) QueryDriver(drvr driver.SQLDriver) driver.SQLDriver { return drvr }

// CreateCopyTable implements driver.ScratchEngine. A column of kind.Unknown has
// no declared type, so SQLite stores each value as it is. With a declared type,
// it could change the text '001' to the number 1, or the reverse. See gh1629.
func (ScratchEngine) CreateCopyTable(ctx context.Context, db sqlz.DB, tblDef *schema.Table) error {
	return execCreateTable(ctx, db, buildCreateTableStmtWithUntypedUnknown(tablefq.New(tblDef.Name), tblDef, true))
}

// Literal implements driver.ScratchEngine.
func (ScratchEngine) Literal(val any) (lit string, ok bool) {
	switch val := val.(type) {
	case string:
		return stringz.SingleQuote(val), true
	case bool:
		return strconv.FormatBool(val), true
	case time.Time:
		// As the driver stores it.
		return stringz.SingleQuote(val.Format("2006-01-02 15:04:05.999999999-07:00")), true
	case int64:
		return strconv.FormatInt(val, 10), true
	case float64:
		switch {
		case math.IsNaN(val):
			return "", false // SQLite has no NaN.
		case math.IsInf(val, 1):
			// SQLite has no literal for infinity, but reads this as one.
			return "9e999", true
		case math.IsInf(val, -1):
			return "-9e999", true
		default:
			return strconv.FormatFloat(val, 'g', -1, 64), true
		}
	case decimal.Decimal:
		// Without a trailing .0, which would make SQLite round a large number.
		return val.String(), true
	case []byte:
		return "x'" + hex.EncodeToString(val) + "'", true
	default:
		return "", false
	}
}

// Holds implements driver.ScratchEngine. What a SQLite column can hold depends
// on the value, not on the column's kind.
func (ScratchEngine) Holds(_ kind.Kind, val any) bool {
	switch val := val.(type) {
	case decimal.Decimal:
		// The zero range is SQLite's.
		return kind.DecimalRange{}.Holds(val.String())
	case float64:
		// SQLite stores NaN as NULL.
		return !math.IsNaN(val)
	case time.Time:
		// SQLite stores the text, and compares that.
		return val.Year() >= 0 && val.Year() <= 9999
	default:
		return true
	}
}

// ChecksCopies implements driver.ScratchEngine. It returns false, because sq has
// always let SQLite change some values. For example, it stores NaN as NULL.
func (ScratchEngine) ChecksCopies() bool { return false }
