// Package sakila holds test constants and such for the sakila test sources.
package sakila

import (
	"slices"

	"github.com/neilotoole/sq/libsq/core/kind"
	"github.com/neilotoole/sq/testh/fixtsrv"
)

// Sakila source handles.
const (
	XLSX             = "@sakila_xlsx"
	XLSXSubset       = "@sakila_xlsx_subset"
	XLSXNoHeader     = "@sakila_xlsx_noheader"
	CSVActor         = "@sakila_csv_actor"
	CSVAddress       = "@sakila_csv_address"
	CSVActorHTTP     = "@sakila_csv_actor_http"
	CSVActorNoHeader = "@sakila_csv_actor_noheader"
	// ParquetActor is the handle for the Parquet sakila actor table.
	// Populated from drivers/csv/testdata/sakila-csv/actor.csv via
	// drivers/parquet/testdata/generate-sakila.sh.
	ParquetActor = "@sakila_parquet_actor"
	// ParquetAddress is the handle for the Parquet sakila address table.
	ParquetAddress   = "@sakila_parquet_address"
	TSVActor         = "@sakila_tsv_actor"
	TSVActorNoHeader = "@sakila_tsv_actor_noheader"
	SL3              = "@sakila_sl3"
	SL3Whitespace    = "@sakila_sl3_whitespace"

	RQ = "@sakila_rq" // rqlite

	// Duck is the handle for the DuckDB sakila DB.
	Duck = "@sakila_duck"
	// DuckWhitespace is the handle for the DuckDB sakila DB
	// with whitespace-containing identifiers.
	DuckWhitespace = "@sakila_duck_whitespace"

	// Pg is the handle for the Postgres sakila DB. The engine version is
	// determined by the image the source DSN points at, not by the handle.
	Pg = "@sakila_pg"
	// My is the handle for the MySQL sakila DB.
	My = "@sakila_my"
	// Maria is the handle for the MariaDB sakila DB. MariaDB is served by the
	// mysql driver, but it is a distinct engine with its own handle, so that
	// tests can tell the two apart and both can be configured at once.
	Maria = "@sakila_maria"
	// MS is the handle for the SQL Server sakila DB.
	MS = "@sakila_ms"
	// CH is the handle for the ClickHouse sakila DB.
	CH = "@sakila_ch"
	// Ora is the handle for the Oracle sakila DB.
	Ora = "@sakila_or"
)

// AllHandles returns all the typical sakila handles. It does not
// include monotable handles such as @sakila_csv_actor.
func AllHandles() []string {
	return []string{SL3, Duck, Pg, My, Maria, MS, CH, Ora, RQ, XLSX}
}

// SQLAll returns every sakila SQL handle: the embedded sources (SQLite,
// DuckDB) and all external engines, including rqlite. It is the union of
// [SQLEmbedded] and [SQLAllExternal]. See [SQLLatest] for the same set minus
// rqlite.
func SQLAll() []string {
	return []string{SL3, Duck, Pg, My, Maria, MS, CH, Ora, RQ}
}

// SQLAllExternal returns the external (non-embedded) SQL handles: every engine
// that needs a running server, including rqlite. It is [SQLAll] minus the
// embedded sources, i.e. the complement of [SQLEmbedded]; together the two
// partition [SQLAll].
func SQLAllExternal() []string {
	return []string{Pg, My, Maria, MS, CH, Ora, RQ}
}

// SQLEmbedded returns the embedded SQL handles: SQLite and DuckDB. These run
// in-process (no separate server or container) and are always available,
// unlike the external engines in [SQLAllExternal]. The SQL prefix is
// deliberate: non-SQL document sources such as CSV and XLSX are also embedded
// (file-based), but are not SQL drivers and are excluded here. Note that
// rqlite, though SQLite-backed, is external: it is reached over the network.
// SQLEmbedded and [SQLAllExternal] partition [SQLAll].
//
// This is a deliberately static, handle-level convenience for the test matrix.
// The production source of truth for the embedded property is the
// driver.Metadata.IsEmbeddedSQL field, set by each driver impl; the handles
// here mirror it for SQLite and DuckDB.
func SQLEmbedded() []string {
	return []string{SL3, Duck}
}

// IsSQLEmbedded reports whether handle is an embedded SQL source (SQLite or
// DuckDB), as opposed to an external engine that needs a running server. It is
// false for non-SQL embedded sources such as CSV. The embedded set is defined
// once, by [SQLEmbedded].
func IsSQLEmbedded(handle string) bool {
	return slices.Contains(SQLEmbedded(), handle)
}

// CrossSourceDests returns the destination handles that origin should be
// paired with in cross-source (origin x dest) tests. Embedded origins
// (SQLite/DuckDB) pair with every handle in [SQLLatest]; external origins pair
// only with the embedded sources plus themselves. This yields
// {embedded} x {target} coverage in both directions, plus same-source
// self-inserts, while excluding the external x external cross pairs: those need
// multiple external containers live at once, grow O(N^2) with the number of SQL
// engines, and can't run under the per-engine CI model. See gh #964.
func CrossSourceDests(origin string) []string {
	if IsSQLEmbedded(origin) {
		return SQLLatest()
	}
	// External origin: embedded dests (both directions of {embedded}x{target})
	// plus origin itself (the single-container same-source insert path).
	return append(SQLEmbedded(), origin)
}

// SQLLatest returns one handle per SQL engine for the standard cross-engine
// test matrix: the embedded sources (SQLite, DuckDB) plus the external engines,
// but excluding rqlite. It is therefore [SQLAll] without rqlite — that single
// handle is the only difference between the two. rqlite is omitted here because
// its driver supports a narrower feature set than the other engines; coverage
// of rqlite goes through [SQLAll].
//
// The name is historical: it dates from when sources were versioned and this
// returned the latest version of each engine. Versions are now a CI matrix
// dimension (gh #958), so there is a single handle per engine. DuckDB is
// included because, being embedded, it exercises read-only/access-mode paths
// the others don't (gh #779).
func SQLLatest() []string {
	return []string{SL3, Duck, Pg, My, Maria, MS, CH, Ora}
}

// Facts regarding the sakila database.
const (
	TblActor          = "actor"
	TblActorCount     = 200
	TblAddress        = "address"
	TblAddressCount   = 603
	TblFilm           = "film"
	TblFilmCount      = 1000
	TblFilmActor      = "film_actor"
	TblFilmActorCount = 5462
	TblPayment        = "payment"
	TblPaymentCount   = 16049

	// TblFilmText is present in every sakila dataset. (The Oracle image now
	// includes it too, as a plain table. See sakiladb/oracle schema notes.)
	TblFilmText                = "film_text"
	ViewActorInfo              = "actor_info"
	ViewFilmList               = "film_list"
	ViewNicerButSlowerFilmList = "nicer_but_slower_film_list"

	MillerEmail  = "MARIA.MILLER@sakilacustomer.org"
	MillerCustID = 7
	MillerAddrID = 11
	MillerCityID = 280
)

// TblActorCols returns table "actor" column names.
func TblActorCols() []string {
	return []string{"actor_id", "first_name", "last_name", "last_update"}
}

// TblActorColKinds returns table "actor" column kinds.
func TblActorColKinds() []kind.Kind {
	return []kind.Kind{kind.Int, kind.Text, kind.Text, kind.Datetime}
}

// TblAddressCols returns table "address" column names.
func TblAddressCols() []string {
	return []string{
		"address_id",
		"address",
		"address2",
		"district",
		"city_id",
		"postal_code",
		"phone",
		"last_update",
	}
}

// TblAddressColKinds returns table "address" column kinds.
func TblAddressColKinds() []kind.Kind {
	return []kind.Kind{
		kind.Int,      // address_id
		kind.Text,     // address
		kind.Text,     // address2
		kind.Text,     // district
		kind.Int,      // city_id
		kind.Int,      // postal_code
		kind.Text,     // phone
		kind.Datetime, // last_update
	}
}

// TblFilmActorCols returns table "film" column names.
func TblFilmActorCols() []string {
	return []string{"actor_id", "film_id", "last_update"}
}

// TblFilmActorColKinds returns table "film_actor" column kinds.
func TblFilmActorColKinds() []kind.Kind {
	return []kind.Kind{kind.Int, kind.Int, kind.Datetime}
}

// TblPaymentCols returns table "payment" column names.
func TblPaymentCols() []string {
	return []string{"payment_id", "customer_id", "staff_id", "rental_id", "amount", "payment_date", "last_update"}
}

// TblPaymentColKinds returns table "payment" column kinds.
func TblPaymentColKinds() []kind.Kind {
	return []kind.Kind{kind.Int, kind.Int, kind.Int, kind.Int, kind.Decimal, kind.Datetime, kind.Datetime}
}

// AllTbls returns all table names.
func AllTbls() []string {
	return []string{
		"actor", "address", "category", "city", "country", "customer", "film", "film_actor",
		"film_category", "film_text", "inventory", "language", "payment", "rental", "staff", "store",
	}
}

// AllTblsViews returns all table AND view names (16 tables + 7 views),
// sorted by name.
func AllTblsViews() []string {
	return []string{
		"actor", "actor_info", "address", "category", "city", "country", "customer", "customer_list", "film",
		"film_actor", "film_category", "film_list", "film_text", "inventory", "language",
		"nicer_but_slower_film_list", "payment", "rental", "sales_by_film_category", "sales_by_store",
		"staff", "staff_list", "store",
	}
}

// URLs for sakila resources. These are served by the local fixture server
// (testh/fixtsrv) over 127.0.0.1, not by a live host, so the suite does not
// depend on network reachability. See gh #1158.

// ActorCSVURL returns the fixture server URL for actor.csv.
func ActorCSVURL() string { return fixtsrv.URL("actor.csv") }

// ActorCSVSize returns the size in bytes of the served actor.csv. It stats
// the file rather than returning a constant, so regenerating the fixture
// needs no edit here.
func ActorCSVSize() int { return fixtsrv.Size("actor.csv") }

// ExcelSubsetURL returns the fixture server URL for sakila_subset.xlsx.
func ExcelSubsetURL() string { return fixtsrv.URL("sakila_subset.xlsx") }

// ExcelURL returns the fixture server URL for sakila.xlsx.
func ExcelURL() string { return fixtsrv.URL("sakila.xlsx") }

// Paths for sakila resources.
const (
	PathSL3              = "drivers/sqlite3/testdata/sakila.db"
	PathDuck             = "drivers/duckdb/testdata/sakila.duckdb"
	PathXLSX             = "drivers/xlsx/testdata/sakila.xlsx"
	PathXLSXSubset       = "drivers/xlsx/testdata/sakila_subset.xlsx"
	PathXLSXActorHeader  = "drivers/xlsx/testdata/actor_header.xlsx"
	PathCSVActor         = "drivers/csv/testdata/sakila-csv/actor.csv"
	PathCSVActorNoHeader = "drivers/csv/testdata/sakila-csv-noheader/actor.csv"
	PathTSVActor         = "drivers/csv/testdata/sakila-tsv/actor.tsv"
	PathTSVActorNoHeader = "drivers/csv/testdata/sakila-tsv-noheader/actor.tsv"
	PathParquetActor     = "drivers/parquet/testdata/sakila-parquet/actor.parquet"
	PathParquetAddress   = "drivers/parquet/testdata/sakila-parquet/address.parquet"
)
