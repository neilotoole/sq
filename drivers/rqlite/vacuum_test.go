package rqlite

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIsVacuum(t *testing.T) {
	for _, input := range []string{
		"VACUUM", "vacuum;", ";VACUUM;;", "VaCuUm main", `VACUUM "main"`,
		"VACUUM INTO 'a;b.db'", "-- lead\n/* comment */ VACUUM; -- tail",
	} {
		t.Run(input, func(t *testing.T) {
			require.True(t, isVacuum(input))
		})
	}
	for _, input := range []string{
		"", ";", "-- VACUUM", "SELECT 'VACUUM'", "VACUUMED", `"VACUUM" main`,
		"EXPLAIN VACUUM", "VACUUM; INSERT INTO t VALUES (1)",
		"INSERT INTO t VALUES (1); VACUUM", "VACUUM; VACUUM",
	} {
		t.Run(input, func(t *testing.T) {
			require.False(t, isVacuum(input))
		})
	}
}

// TestVacuumTransactionWrapper verifies the actual HTTP transaction flag and
// its restoration on a reused database/sql connection, including error paths.
func TestVacuumTransactionWrapper(t *testing.T) {
	for _, query := range []string{"VACUUM", "-- lead\n/* block */ vacuum main;", "VACUUM missing"} {
		t.Run(query, func(t *testing.T) {
			var host string
			discovery := newRqliteMockHandler(&host)
			transactions := make(chan bool, 4)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/db/execute" {
					discovery.ServeHTTP(w, r)
					return
				}
				transactions <- r.URL.Query().Has("transaction")
				w.Header().Set("Content-Type", "application/json")
				var statements [][]any
				if err := json.NewDecoder(r.Body).Decode(&statements); err != nil {
					t.Errorf("decode execute request: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				stmt, _ := statements[0][0].(string)
				switch {
				case strings.Contains(stmt, "missing"):
					_, _ = w.Write([]byte(`{"results":[{"error":"unknown database missing"}]}`))
				case strings.Contains(strings.ToUpper(stmt), "VACUUM") && r.URL.Query().Has("transaction"):
					_, _ = w.Write([]byte(`{"results":[{"error":"cannot VACUUM from within a transaction"}]}`))
				default:
					_, _ = w.Write([]byte(`{"results":[{"rows_affected":1,"last_insert_id":1}]}`))
				}
			}))
			t.Cleanup(server.Close)
			host = server.Listener.Addr().String()
			db := sql.OpenDB(newTestConnector(server.URL, newTransport(true)))
			t.Cleanup(func() { _ = db.Close() })
			db.SetMaxOpenConns(1)

			_, err := db.ExecContext(t.Context(), query)
			if strings.Contains(query, "missing") {
				require.ErrorContains(t, err, "unknown database missing")
			} else {
				require.NoError(t, err)
			}
			require.False(t, <-transactions, "VACUUM must not be wrapped in a transaction")

			_, err = db.ExecContext(t.Context(), "INSERT INTO t VALUES (1)")
			require.NoError(t, err)
			require.True(t, <-transactions, "the pooled connection must restore transaction wrapping")

			_, err = db.ExecContext(t.Context(), "VACUUM; INSERT INTO t VALUES (2)")
			require.ErrorContains(t, err, "cannot VACUUM from within a transaction")
			require.True(t, <-transactions, "a batch must retain transaction wrapping")
		})
	}
}
