package sqlparser_test

import (
	"sync"
	"testing"

	"github.com/neilotoole/sq/drivers/sqlite3/sqlparser"
	"github.com/neilotoole/sq/testh/tu"
)

// TestSQLParser_Concurrent runs the SQLite DDL parser from many goroutines at
// once. The ANTLR Go runtime shares its DFA cache across all parser instances
// and isn't safe for concurrent use, so the parse functions serialize access
// to it (#1514). Without that, this fails under -race.
//
// The race happens only while the shared DFA is still being built, so the test
// runs in a fresh process: in this one, the package's other tests have already
// warmed the DFA, and the test would pass even without the lock.
func TestSQLParser_Concurrent(t *testing.T) {
	t.Parallel()
	if !tu.InFreshProcess(t) {
		return
	}

	tables := []string{
		`CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`,
		`CREATE TABLE "main"."t" (id INTEGER NOT NULL, price INTEGER CHECK (price > 0))`,
		`CREATE TABLE t (price INTEGER, discount INTEGER, CHECK (price > discount))`,
		`CREATE TABLE film_actor (actor_id INTEGER REFERENCES actor (actor_id),
			film_id INTEGER, PRIMARY KEY (actor_id, film_id),
			FOREIGN KEY (film_id) REFERENCES film (film_id) ON DELETE CASCADE)`,
		`CREATE TABLE t (name TEXT COLLATE NOCASE DEFAULT 'x', ts DATETIME DEFAULT CURRENT_TIMESTAMP)`,
	}
	indexes := []string{
		`CREATE INDEX idx_actor_name ON actor (first_name)`,
		`CREATE UNIQUE INDEX "idx_actor_name" ON "actor" ("first_name", "last_name") WHERE last_name IS NOT NULL`,
	}
	triggers := []string{
		`CREATE TRIGGER trg_bi BEFORE INSERT ON actor BEGIN SELECT 1; END`,
		`CREATE TRIGGER trg_au AFTER UPDATE OF first_name ON actor FOR EACH ROW
			BEGIN UPDATE actor SET last_update = CURRENT_TIMESTAMP WHERE actor_id = NEW.actor_id; END`,
	}

	check := func(err error, stmt string) bool {
		if err != nil {
			t.Errorf("%q: %v", stmt, err)
			return false
		}
		return true
	}

	var ready, done sync.WaitGroup
	start := make(chan struct{})
	for i := range 64 {
		ready.Add(1)
		done.Go(func() {
			ready.Done()
			<-start

			for j := range tables {
				stmt := tables[(i+j)%len(tables)]
				_, err := sqlparser.ExtractCreateTableStmtColDefs(stmt)
				if !check(err, stmt) {
					return
				}
				_, err = sqlparser.ExtractForeignTableRefsFromCreateTableStmt(stmt)
				if !check(err, stmt) {
					return
				}
			}
			for j := range indexes {
				stmt := indexes[(i+j)%len(indexes)]
				_, err := sqlparser.RewriteCreateIndexStmt(stmt, `"idx2"`, `"actor2"`)
				if !check(err, stmt) {
					return
				}
			}
			for j := range triggers {
				stmt := triggers[(i+j)%len(triggers)]
				_, err := sqlparser.RewriteCreateTriggerStmt(stmt, `"trg2"`,
					map[string]string{"idx": `"idx2"`})
				if !check(err, stmt) {
					return
				}
			}
		})
	}
	ready.Wait()
	close(start)
	done.Wait()
}
