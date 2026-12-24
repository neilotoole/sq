// Command bqfixture manages the BigQuery Sakila test fixture, in the project
// that envar SQ_TEST_SRC__SAKILA_BQ names. Run it from the repo root:
//
//	go run ./drivers/bigquery/bqfixture/cmd/bqfixture <command>
//
// Commands:
//
//	check-env       Check the envar, and that the credentials file is valid.
//	                It makes no request, so the login itself isn't checked.
//	sweep           Delete the run datasets that are more than 24 hours old.
//	drop <dataset>  Delete one fixture dataset, of any age. It's not an error
//	                if the dataset doesn't exist.
//
// Only datasets that the fixture created are ever deleted: those named
// sq_test_* that have the label sq_test_fixture. The exit code is 1 if the
// command fails, and 2 if its args are invalid.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/neilotoole/sq/drivers/bigquery/bqfixture"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// cmdTimeout limits a command, so that a CI step gets an error to report
// instead of being killed.
const cmdTimeout = 2 * time.Minute

const usage = `usage: bqfixture <command>

commands:
  check-env       check envar ` + bqfixture.EnvVar + ` and the credentials file
  sweep           delete the run datasets that are more than 24 hours old
  drop <dataset>  delete one fixture dataset
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr, newFixture)
	stop()
	os.Exit(code)
}

// fixture has the methods of *bqfixture.Fixture that the commands use.
type fixture interface {
	Sweep(ctx context.Context) (deleted []string, err error)
	Drop(ctx context.Context, name string) (deleted bool, err error)
	Close() error
}

// newFixtureFunc returns the fixture for cfg. Tests can replace newFixture.
type newFixtureFunc func(ctx context.Context, cfg *bqfixture.Config) (fixture, error)

func newFixture(ctx context.Context, cfg *bqfixture.Config) (fixture, error) {
	return bqfixture.New(ctx, cfg)
}

// run runs the command in args, and returns the exit code.
func run(ctx context.Context, args []string, stdout, stderr io.Writer, newFx newFixtureFunc) int {
	wantArgs := map[string]int{"check-env": 1, "sweep": 1, "drop": 2}
	if len(args) == 0 || len(args) != wantArgs[args[0]] {
		fmt.Fprint(stderr, usage)
		return 2
	}

	ctx, cancel := context.WithTimeout(ctx, cmdTimeout)
	defer cancel()
	if err := runFixture(ctx, args, stdout, newFx); err != nil {
		fmt.Fprintln(stderr, "bqfixture:", err)
		return 1
	}
	return 0
}

// runFixture runs the command in args, which are valid.
func runFixture(ctx context.Context, args []string, stdout io.Writer, newFx newFixtureFunc) error {
	cfg, skipReason, err := bqfixture.LoadConfig()
	if err != nil {
		return err
	}
	if skipReason != "" {
		return errz.New(skipReason)
	}
	fx, err := newFx(ctx, cfg)
	if err != nil {
		return err
	}
	defer fx.Close()

	switch args[0] {
	case "check-env":
		fmt.Fprintln(stdout, "ok")

	case "sweep":
		deleted, err := fx.Sweep(ctx)
		for _, name := range deleted {
			fmt.Fprintln(stdout, "deleted", name)
		}
		if err != nil {
			return err
		}
		if len(deleted) == 0 {
			fmt.Fprintln(stdout, "no old datasets to delete")
		}

	case "drop":
		deleted, err := fx.Drop(ctx, args[1])
		if err != nil {
			return err
		}
		if deleted {
			fmt.Fprintln(stdout, "deleted", args[1])
		} else {
			fmt.Fprintln(stdout, args[1], "doesn't exist")
		}
	}
	return nil
}
