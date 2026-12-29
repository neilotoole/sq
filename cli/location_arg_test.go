package cli_test

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/lg"
)

// TestLocationArg_OmitsPassword tests commands that take the name of a source, group or table, when
// the user types a location instead. Neither the error nor the log can have its password.
func TestLocationArg_OmitsPassword(t *testing.T) {
	for _, loc := range []string{
		"rqlite://alice:hunter2@h:1",
		"postgres://alice:hunter2@db.example.com/sakila",
		"foo://alice:hunter2@h/d",
		"alice:hunter2@tcp(h:3306)/sakila",
		"server=h;user id=alice;password=hunter2",
		"@alice:hunter2@h",
		"@alice:hunter2.x@h/d",
		"alice/hunter2@h",
		"https://h/hooks/hunter2",
		"password=hunter2",
		"host=h\nuser=alice\npassword=hunter2",
		"host=h\tpassword=hunter2",
		"/data/x.duckdb?s3_secret_access_key=hunter2",
		"h/d?token=hunter2",
	} {
		for _, args := range [][]string{
			{"ping", loc},
			{"rm", loc},
			{"mv", loc, "@foo"},
			{"mv", "@foo", loc},
			{"src", loc},
			{"group", loc},
			{"ls", loc},
			{"inspect", loc},
			{"tbl", "drop", loc},
			{"tbl", "truncate", loc},
			{"tbl", "copy", loc},
			{"cache", "clear", loc},
			{"cache", "enable", loc},
			{"cache", "tree", loc},
			{"config", "get", "--src", loc, "log"},
			{"config", "set", "--src", loc, "log", "true"},
			{"config", "ls", "--src", loc},
			{"config", "edit", loc},
			{"db", "dump", "catalog", loc},
			{"db", "exec", "--print", loc},
			{"diff", loc, "@foo"},
			{"diff", "@foo", loc},
			{"sql", "--src", loc, "SELECT 1"},
			{"sql", "--src.schema", loc, "SELECT 1"},
			{"inspect", "--src.schema", loc},
			{"--src.schema", loc, ".actor"},
			{"add", "--handle", loc, "/tmp/x.csv"},
			{"add", "--driver", loc, "/tmp/x.csv"},
			{"add", "--driver", loc, "foo://h/d"},
		} {
			t.Run(args[0], func(t *testing.T) { // The log has the name of the test.
				var log bytes.Buffer
				ctx := lg.NewContext(t.Context(),
					slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
				tr := testrun.New(ctx, t, nil).Hush()
				err := tr.Exec(args...)
				require.Error(t, err, args)
				for _, got := range []string{tr.Out.String(), tr.ErrOut.String(), log.String(), err.Error()} {
					require.NotContains(t, got, "hunter2", args)
				}
			})
		}
	}
}
