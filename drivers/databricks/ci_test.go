package databricks_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/libsq/core/stringz"
	"github.com/neilotoole/sq/testh/sakila"
	"github.com/neilotoole/sq/testh/tu"
)

// wantRowCounts holds every Sakila table's row count, as in sq's MySQL
// Sakila.
var wantRowCounts = map[string]int{
	sakila.TblActor: sakila.TblActorCount, sakila.TblAddress: sakila.TblAddressCount,
	"category": 16, "city": 600, "country": 109, "customer": 599,
	sakila.TblFilm: sakila.TblFilmCount, sakila.TblFilmActor: sakila.TblFilmActorCount,
	"film_category": 1000, "film_text": 1000, "inventory": 4581, "language": 6,
	sakila.TblPayment: sakila.TblPaymentCount, "rental": 16044, "staff": 2, "store": 2,
}

// wantPKs holds every Sakila table's primary key columns, in key order.
var wantPKs = map[string]string{
	"actor": "actor_id", "address": "address_id", "category": "category_id", "city": "city_id",
	"country": "country_id", "customer": "customer_id", "film": "film_id",
	"film_actor": "actor_id,film_id", "film_category": "film_id,category_id", "film_text": "film_id",
	"inventory": "inventory_id", "language": "language_id", "payment": "payment_id",
	"rental": "rental_id", "staff": "staff_id", "store": "store_id",
}

// wantFKs holds the 22 foreign keys as "child(cols)->parent(cols)".
var wantFKs = map[string]string{
	"fk_address_city":           "address(city_id)->city(city_id)",
	"fk_city_country":           "city(country_id)->country(country_id)",
	"fk_customer_address":       "customer(address_id)->address(address_id)",
	"fk_customer_store":         "customer(store_id)->store(store_id)",
	"fk_film_actor_actor":       "film_actor(actor_id)->actor(actor_id)",
	"fk_film_actor_film":        "film_actor(film_id)->film(film_id)",
	"fk_film_category_category": "film_category(category_id)->category(category_id)",
	"fk_film_category_film":     "film_category(film_id)->film(film_id)",
	"fk_film_language":          "film(language_id)->language(language_id)",
	"fk_film_language_original": "film(original_language_id)->language(language_id)",
	"fk_inventory_film":         "inventory(film_id)->film(film_id)",
	"fk_inventory_store":        "inventory(store_id)->store(store_id)",
	"fk_payment_customer":       "payment(customer_id)->customer(customer_id)",
	"fk_payment_rental":         "payment(rental_id)->rental(rental_id)",
	"fk_payment_staff":          "payment(staff_id)->staff(staff_id)",
	"fk_rental_customer":        "rental(customer_id)->customer(customer_id)",
	"fk_rental_inventory":       "rental(inventory_id)->inventory(inventory_id)",
	"fk_rental_staff":           "rental(staff_id)->staff(staff_id)",
	"fk_staff_address":          "staff(address_id)->address(address_id)",
	"fk_staff_store":            "staff(store_id)->store(store_id)",
	"fk_store_address":          "store(address_id)->address(address_id)",
	"fk_store_staff":            "store(manager_staff_id)->staff(staff_id)",
}

// TestDatabricksSakila checks the Databricks Sakila fixture: that it builds,
// and that its namespace, data, constraints, views and types match sq's
// MySQL Sakila. It needs envar SQ_TEST_SRC__SAKILA_DBX.
//
// It queries through the fixture's REST client, not sq's driver.
//
// Other tests write scratch tables to the same schema while it runs (a
// CopyTable of actor carries actor's primary key), so the constraint checks
// look only at Sakila's own tables.
func TestDatabricksSakila(t *testing.T) {
	tu.SkipShort(t, true)
	cfg, skip, err := dbxfixture.LoadConfig()
	require.NoError(t, err)
	if skip != "" {
		t.Skip(skip)
	}

	ctx := testContext(t)
	catalog, schema, err := dbxfixture.Ensure(ctx)
	require.NoError(t, dbxfixture.Redact(err))
	require.Equal(t, dbxfixture.Schema, schema)

	fx, err := dbxfixture.New(cfg)
	require.NoError(t, err)
	db := &sakilaDB{ctx: ctx, fx: fx, catalog: catalog}

	t.Run("namespace", func(t *testing.T) { checkNamespace(t, db) })
	t.Run("row_counts", func(t *testing.T) { checkRowCounts(t, db) })
	t.Run("primary_keys", func(t *testing.T) { checkPrimaryKeys(t, db) })
	t.Run("foreign_keys", func(t *testing.T) { checkForeignKeys(t, db) })
	t.Run("checks", func(t *testing.T) { checkChecks(t, db) })
	t.Run("check_enforced", func(t *testing.T) { checkCheckEnforced(t, db) })
	t.Run("views", func(t *testing.T) { checkViews(t, db) })
	t.Run("types", func(t *testing.T) { checkTypes(t, db) })
	t.Run("scratch_write", func(t *testing.T) { checkScratchWrite(t, db) })
}

// sakilaDB queries the fixture's Sakila catalog.
type sakilaDB struct {
	ctx     context.Context
	fx      *dbxfixture.Fixture
	catalog string
}

// query returns the rows of q, each as a slice of strings (NULL as "").
func (db *sakilaDB) query(t *testing.T, q string) [][]string {
	t.Helper()
	rows, err := db.fx.Query(db.ctx, db.catalog, q)
	require.NoError(t, dbxfixture.Redact(err), q)
	out := make([][]string, len(rows))
	for i, r := range rows {
		out[i] = make([]string, len(r))
		for j, v := range r {
			if v != nil {
				out[i][j] = *v
			}
		}
	}
	return out
}

// testContext returns a context that ends before the test binary's
// deadline, so that a statement stuck on the warehouse is canceled on the
// server, and cleanups still run, before "go test -timeout" kills the
// process. The margin is 3 minutes (a statement's submit, its cancel and
// drain, then a cleanup statement), or a quarter of the time left if that
// is less, so that a short -timeout still leaves time to run.
func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx := context.Background()
	if dl, ok := t.Deadline(); ok {
		margin := min(3*time.Minute, time.Until(dl)/4)
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, dl.Add(-margin))
		t.Cleanup(cancel)
	}
	return ctx
}

// exec runs q, returning its error with the token redacted.
func (db *sakilaDB) exec(t *testing.T, q string) error {
	t.Helper()
	_, err := db.fx.Query(db.ctx, db.catalog, q)
	return dbxfixture.Redact(err)
}

// requireRunCatalog skips the test unless db's catalog is a run catalog
// (see dbxfixture.IsRunCatalog). A check that writes scratch tables calls it
// first, so that it never writes to a pinned catalog.
func (db *sakilaDB) requireRunCatalog(t *testing.T) {
	t.Helper()
	if !dbxfixture.IsRunCatalog(db.catalog) {
		t.Skipf("catalog {%s} isn't a run catalog", db.catalog)
	}
}

// dropOnCleanup drops scratch table tbl when the test ends. Call it before
// creating tbl: a CREATE whose response is lost may still have committed.
// The drop runs under its own deadline, so it runs even if db.ctx has
// ended, and a failed drop fails the test: a pinned catalog is never swept.
func (db *sakilaDB) dropOnCleanup(t *testing.T, tbl string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(db.ctx), time.Minute)
		defer cancel()
		if _, err := db.fx.Query(ctx, db.catalog, "DROP TABLE IF EXISTS "+tbl); err != nil {
			t.Errorf("drop scratch table {%s}: %v", tbl, dbxfixture.Redact(err))
		}
	})
}

func checkNamespace(t *testing.T, db *sakilaDB) {
	t.Helper()
	got := db.query(t, "SELECT current_catalog(), current_schema()")
	require.Equal(t, [][]string{{db.catalog, dbxfixture.Schema}}, got)
}

func checkRowCounts(t *testing.T, db *sakilaDB) {
	t.Helper()
	require.Len(t, wantRowCounts, len(sakila.AllTbls()))
	// One statement for all tables: each statement costs a second or two.
	parts := make([]string, 0, len(sakila.AllTbls()))
	want := make([][]string, 0, len(sakila.AllTbls()))
	for _, tbl := range sakila.AllTbls() {
		parts = append(parts, "SELECT '"+tbl+"', count(*) FROM "+tbl)
		want = append(want, []string{tbl, strconv.Itoa(wantRowCounts[tbl])})
	}
	got := db.query(t, "SELECT * FROM ("+strings.Join(parts, " UNION ALL ")+") ORDER BY 1")
	require.Equal(t, want, got)
}

// sakilaTblList returns Sakila's tables as a SQL list of string literals,
// for an IN clause.
func sakilaTblList() string {
	return "('" + strings.Join(sakila.AllTbls(), "', '") + "')"
}

func checkPrimaryKeys(t *testing.T, db *sakilaDB) {
	t.Helper()
	rows := db.query(t, `SELECT kcu.table_name, kcu.column_name
FROM information_schema.table_constraints tc
JOIN information_schema.key_column_usage kcu
  ON kcu.constraint_schema = tc.constraint_schema AND kcu.constraint_name = tc.constraint_name
WHERE tc.table_schema = 'sakila' AND tc.constraint_type = 'PRIMARY KEY'
  AND tc.table_name IN `+sakilaTblList()+`
ORDER BY kcu.table_name, kcu.ordinal_position`)
	got := map[string]string{}
	for _, r := range rows {
		if got[r[0]] != "" {
			got[r[0]] += ","
		}
		got[r[0]] += r[1]
	}
	require.Equal(t, wantPKs, got)
}

func checkForeignKeys(t *testing.T, db *sakilaDB) {
	t.Helper()
	// Each FK's columns, with the parent PK column at the same position.
	rows := db.query(t, `SELECT rc.constraint_name, fk.table_name, fk.column_name,
  pk.table_name, pk.column_name, rc.unique_constraint_catalog
FROM information_schema.referential_constraints rc
JOIN information_schema.key_column_usage fk
  ON fk.constraint_schema = rc.constraint_schema AND fk.constraint_name = rc.constraint_name
JOIN information_schema.key_column_usage pk
  ON pk.constraint_schema = rc.unique_constraint_schema
  AND pk.constraint_name = rc.unique_constraint_name
  AND pk.ordinal_position = fk.position_in_unique_constraint
WHERE rc.constraint_schema = 'sakila' AND fk.table_name IN `+sakilaTblList()+`
ORDER BY rc.constraint_name, fk.ordinal_position`)
	type fk struct{ child, childCols, parent, parentCols string }
	fks := map[string]*fk{}
	for _, r := range rows {
		require.Equal(t, db.catalog, r[5], "FK %s must target the run catalog", r[0])
		f := fks[r[0]]
		if f == nil {
			f = &fk{child: r[1], parent: r[3]}
			fks[r[0]] = f
		} else {
			f.childCols += ","
			f.parentCols += ","
		}
		f.childCols += r[2]
		f.parentCols += r[4]
	}
	got := map[string]string{}
	for name, f := range fks {
		got[name] = f.child + "(" + f.childCols + ")->" + f.parent + "(" + f.parentCols + ")"
	}
	require.Equal(t, wantFKs, got)
}

func checkChecks(t *testing.T, db *sakilaDB) {
	t.Helper()
	props, raw := map[string]string{}, map[string]string{}
	for _, r := range db.query(t, "SHOW TBLPROPERTIES film") {
		props[r[0]], raw[r[0]] = strings.ToLower(r[1]), r[1]
	}
	// Delta records CHECK constraints as table properties, with the
	// constraint name in lower case.
	require.Contains(t, props["delta.constraints.check_special_rating"], "rating is null")
	require.Contains(t, props["delta.constraints.check_special_rating"], "'nc-17'")
	require.Contains(t, props["delta.constraints.check_special_features"], "forall")
	require.Contains(t, props["delta.constraints.check_special_features"], "'behind the scenes'")
	require.NotEmpty(t, raw["delta.constraints.check_special_rating"])
}

// checkCheckEnforced checks the enforcement of the fixture's own rating
// constraint, copied onto a scratch table: Sakila's own rows never change.
func checkCheckEnforced(t *testing.T, db *sakilaDB) {
	t.Helper()
	db.requireRunCatalog(t)
	var expr string
	for _, r := range db.query(t, "SHOW TBLPROPERTIES film") {
		if r[0] == "delta.constraints.check_special_rating" {
			expr = r[1]
		}
	}
	require.NotEmpty(t, expr)
	tbl := stringz.UniqTableName("film")
	db.dropOnCleanup(t, tbl)
	require.NoError(t, db.exec(t, "CREATE TABLE "+tbl+" AS SELECT * FROM film WHERE film_id = 1"))
	require.NoError(t, db.exec(t, "ALTER TABLE "+tbl+" ADD CONSTRAINT CHECK_special_rating CHECK ("+expr+")"))
	require.NoError(t, db.exec(t, "INSERT INTO "+tbl+" SELECT * FROM film WHERE film_id = 2"))
	insertRating := func(id int, rating string) error {
		return db.exec(t, "INSERT INTO "+tbl+
			" SELECT film_id + "+strconv.Itoa(id)+", title, description, release_year, language_id,"+
			" original_language_id, rental_duration, rental_rate, length, replacement_cost, "+rating+","+
			" special_features, last_update FROM film WHERE film_id = 3")
	}
	require.NoError(t, insertRating(10000, "NULL"), "the constraint allows a NULL rating")
	err := insertRating(20000, "'XXX'")
	require.Error(t, err)
	require.Contains(t, strings.ToLower(err.Error()), "check_special_rating")
}

func checkViews(t *testing.T, db *sakilaDB) {
	t.Helper()
	got := db.query(t, "SHOW VIEWS")
	var names []string
	for _, r := range got {
		names = append(names, r[1])
	}
	require.ElementsMatch(t, sakila.AllViews(), names)

	// Values from sakiladb/mysql's views.
	require.Equal(t, [][]string{
		{"1", "Documentary", "CHRISTIAN GABLE, JOHNNY CAGE, LUCILLE TRACY, MARY KEITEL, MENA TEMPLE, " +
			"OPRAH KILMER, PENELOPE GUINESS, ROCK DUKAKIS, SANDRA PECK, WARREN NOLTE"},
		{"2", "Horror", "BOB FAWCETT, CHRIS DEPP, MINNIE ZELLWEGER, SEAN GUINESS"},
		{"3", "Documentary", "BOB FAWCETT, CAMERON STREEP, JULIANNE DENCH, NICK WAHLBERG, RAY JOHANSSON"},
	}, db.query(t, "SELECT FID, category, actors FROM film_list WHERE FID IN (1, 2, 3) ORDER BY FID"))

	require.Equal(t, [][]string{{
		"1",
		"Animation: ANACONDA CONFESSIONS; Children: LANGUAGE COWBOY; Classics: COLOR PHILADELPHIA, " +
			"WESTWARD SEABISCUIT; Comedy: VERTIGO NORTHWEST; Documentary: ACADEMY DINOSAUR; Family: KING " +
			"EVOLUTION, SPLASH GUMP; Foreign: MULHOLLAND BEAST; Games: BULWORTH COMMANDMENTS, HUMAN " +
			"GRAFFITI; Horror: ELEPHANT TROJAN, LADY STAGE, RULES HUMAN; Music: WIZARD COLDBLOODED; New: " +
			"ANGELS LIFE, OKLAHOMA JUMANJI; Sci-Fi: CHEAPER CLYDE; Sports: GLEAMING JAWBREAKER",
	}}, db.query(t, "SELECT actor_id, film_info FROM actor_info WHERE actor_id = 1"))
}

func checkTypes(t *testing.T, db *sakilaDB) {
	t.Helper()
	got := db.query(t, `SELECT table_name, column_name, full_data_type FROM information_schema.columns
WHERE table_schema = 'sakila' AND (
  (table_name = 'actor' AND column_name = 'last_update') OR
  (table_name = 'film' AND column_name = 'special_features') OR
  (table_name = 'customer' AND column_name = 'active'))
ORDER BY table_name`)
	require.Equal(t, [][]string{
		{"actor", "last_update", "timestamp_ntz"},
		{"customer", "active", "boolean"},
		{"film", "special_features", "array<string>"},
	}, got)

	require.Equal(t, [][]string{{"2006-02-15 04:34:33"}},
		db.query(t, "SELECT CAST(last_update AS STRING) FROM actor WHERE actor_id = 1"))
	require.Equal(t, [][]string{{`["Deleted Scenes","Behind the Scenes"]`}},
		db.query(t, "SELECT to_json(special_features) FROM film WHERE film_id = 1"))
}

func checkScratchWrite(t *testing.T, db *sakilaDB) {
	t.Helper()
	db.requireRunCatalog(t)
	tbl := stringz.UniqTableName("actor")
	db.dropOnCleanup(t, tbl)
	require.NoError(t, db.exec(t, "CREATE TABLE "+tbl+" AS SELECT * FROM actor"))
	require.NoError(t, db.exec(t, "INSERT INTO "+tbl+
		" VALUES (9001, 'ADA', 'LOVELACE', TIMESTAMP_NTZ'2026-12-09 00:00:00')"))
	require.NoError(t, db.exec(t, "UPDATE "+tbl+" SET last_name = 'BYRON' WHERE actor_id = 9001"))
	require.Equal(t, [][]string{{"201", "BYRON"}},
		db.query(t, "SELECT count(*), max(CASE WHEN actor_id = 9001 THEN last_name END) FROM "+tbl))
	require.Equal(t, [][]string{{strconv.Itoa(sakila.TblActorCount)}}, db.query(t, "SELECT count(*) FROM actor"))
}

// TestDatabricksSakila_ScratchWritesNeedRunCatalog verifies that the checks
// of TestDatabricksSakila that write scratch tables skip, before they send
// anything, when the catalog isn't a run catalog, such as a developer's
// pinned catalog. The fixture's location names a closed port, so a check
// that tried to write would fail rather than skip.
func TestDatabricksSakila_ScratchWritesNeedRunCatalog(t *testing.T) {
	cfg, err := dbxfixture.ParseLocation("databricks://token:fake@localhost:1/sql/1.0/warehouses/fake")
	require.NoError(t, err)
	fx, err := dbxfixture.New(cfg)
	require.NoError(t, err)
	db := &sakilaDB{ctx: t.Context(), fx: fx, catalog: "sq_test_pinned"}
	require.False(t, dbxfixture.IsRunCatalog(db.catalog))

	checks := map[string]func(*testing.T, *sakilaDB){
		"check_enforced": checkCheckEnforced,
		"scratch_write":  checkScratchWrite,
	}
	for name, check := range checks {
		var subT *testing.T
		t.Run(name, func(t *testing.T) {
			subT = t
			check(t, db)
		})
		require.False(t, subT.Failed(), name)
		require.True(t, subT.Skipped(), name)
	}
}
