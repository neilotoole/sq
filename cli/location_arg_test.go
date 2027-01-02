package cli_test

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/cli/testrun"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/testh"
	"github.com/neilotoole/sq/testh/sakila"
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
		"a:/hunter2?tail@tcp4(h:3306)/d",
		"@h.PWD=hunter2",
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

// TestLocationArg_SchemaFlag is like TestLocationArg_OmitsPassword, for --src.schema. A command reads
// that only if there's a source.
func TestLocationArg_SchemaFlag(t *testing.T) {
	th := testh.New(t)
	src := th.Source(sakila.SL3)
	for _, loc := range []string{
		"postgres://alice:hunter2@db.example.com/sakila",
		"alice:hunter2@tcp(h:3306)/sakila",
		"host=h password=hunter2",
	} {
		for _, args := range [][]string{
			{"sql", "--src.schema", loc, "SELECT 1"},
			{"inspect", "--src.schema", loc},
			{"--src.schema", loc, ".actor"},
		} {
			tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
			err := tr.Exec(args...)
			require.ErrorContains(t, err, "must be a name, not a location", args)
			require.NotContains(t, tr.Out.String()+tr.ErrOut.String()+err.Error(), "hunter2", args)
		}
	}

	tr := testrun.New(th.Context, t, nil).Hush().Add(*src)
	require.ErrorContains(t, tr.Exec("sql", "--src.schema", "sales;", "SELECT 1"), `invalid catalog.schema "sales;"`)
}

func TestLocationArg_AsQuery_OmitsPassword(t *testing.T) {
	for _, loc := range []string{
		"postgres://alice:hunter2@host/db",
		"https://h/hooks/hunter2",
		"alice:hunter2@tcp(h:3306)/sakila",
		"server=h;user id=alice;password=hunter2",
		"/data/x.duckdb?s3_secret_access_key=hunter2",
	} {
		for _, args := range [][]string{
			{loc},
			{"slq", loc},
			{"slq", "--error.format=json", loc},
		} {
			name := "implicit"
			switch {
			case args[0] == "slq" && len(args) > 1:
				name = "slq-json"
			case args[0] == "slq":
				name = "slq"
			}
			t.Run(name, func(t *testing.T) {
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

func TestAdd_AttachedPasswordDoesNotLeak(t *testing.T) {
	for _, args := range [][]string{
		{"add", "./x.csv", "-phunter2"},
		{"add", "-phunter2", "./x.csv"},
		{"add", "./x.csv", "-p=hunter2"},
		{"add", "./x.csv", "--password=hunter2"},
	} {
		tr := testrun.New(t.Context(), t, nil).Hush()
		err := tr.Exec(args...)
		require.Error(t, err, args)
		require.NotContains(t, err.Error(), "unter2", args)
		require.Contains(t, err.Error(), "--password", args)
	}
}
