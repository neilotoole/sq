// Command dbxfixture manages the Databricks Sakila test fixture in the
// workspace named by envar SQ_TEST_SRC__SAKILA_DBX. Run it from the repo
// root:
//
//	go run ./drivers/databricks/dbxfixture/cmd/dbxfixture <command>
//
// Commands:
//
//	ensure                  Build the catalog, or reuse it, and print it.
//	sweep [--older-than D]  Delete run catalogs older than D (default 6h).
//	                        A catalog still building is kept until it looks
//	                        abandoned (10 minutes old by both its creation
//	                        time and its marker), whatever D is.
//	drop <name>             Delete one fixture catalog.
//	check-env [--ci]        Validate the envar. With --ci, also reject any
//	                        query string or fragment (CI appends the
//	                        catalog), surrounding whitespace, and a prefix
//	                        or token that differs from the text the
//	                        workflow masks: the prefix must be lowercase
//	                        databricks://token: and the token unencoded.
//	spend --max-usd N       Print "over" if the account's usage this month, at
//	                        list price, is N dollars or more, else "under".
//	                        If some usage has no price, it says which, and
//	                        fails unless the rest is N dollars or more. Free
//	                        Genie usage counts as $0 while it has no price.
//	                        It never prints the amount, since CI logs are
//	                        public. It starts the warehouse if it's stopped.
//	failures <test.json>    Print the name, elapsed time and error text of
//	                        each failed test in "go test -json" output,
//	                        redacted for a public log. Also print the tests
//	                        still running when a test binary timed out or
//	                        exited early. If the envar isn't valid, print no
//	                        error text.
//
// Output never contains the access token. Errors don't contain the workspace's
// host or warehouse ID either.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/neilotoole/sq/drivers/databricks/dbxfixture"
	"github.com/neilotoole/sq/libsq/core/errz"
)

// maskPrefix is what the CI workflow strips from the envar to find the text
// to mask.
const maskPrefix = "databricks://token:"

// cmdTimeout bounds the drop, sweep and spend commands, below the 3-minute timeout
// of their CI steps, so a slow API yields an error the step can report, not
// a killed step.
const cmdTimeout = 2 * time.Minute

const usage = `usage: dbxfixture <command>

commands:
  ensure                  build the catalog, or reuse it, and print it
  sweep [--older-than D]  delete run catalogs older than D (default 6h);
                          one still building is kept until it looks abandoned
  drop <name>             delete one fixture catalog
  check-env [--ci]        validate envar ` + dbxfixture.EnvVar + `
  spend --max-usd N       print whether this month's usage is over or under N dollars
  failures <test.json>    print each failed test's name, time and redacted error
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run runs the command in args and returns the exit code: 0 for success, 1
// for an error, 2 for a usage error.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}

	cmd, rest := args[0], args[1:]
	var err error
	switch cmd {
	case "check-env":
		fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
		fs.SetOutput(stderr)
		ci := fs.Bool("ci", false,
			"also reject a query string or fragment, surrounding whitespace, and an encoded token")
		if fs.Parse(rest) != nil || fs.NArg() != 0 {
			return 2
		}
		if err = checkEnv(*ci); err == nil {
			fmt.Fprintln(stdout, "ok")
		}

	case "ensure":
		if len(rest) != 0 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		var fx *dbxfixture.Fixture
		if fx, err = newFixture(); err == nil {
			var catalog, schema string
			if catalog, schema, err = fx.Ensure(ctx); err == nil {
				fmt.Fprintln(stdout, catalog+"."+schema)
			}
		}

	case "sweep":
		fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
		fs.SetOutput(stderr)
		olderThan := fs.Duration("older-than", 6*time.Hour, "delete run catalogs older than this")
		if fs.Parse(rest) != nil || fs.NArg() != 0 {
			return 2
		}
		var fx *dbxfixture.Fixture
		if fx, err = newFixture(); err == nil {
			sctx, cancel := context.WithTimeout(ctx, cmdTimeout)
			var deleted []string
			deleted, err = fx.Sweep(sctx, *olderThan)
			cancel()
			for _, name := range deleted {
				fmt.Fprintln(stdout, "deleted", name)
			}
		}

	case "drop":
		if len(rest) != 1 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		var fx *dbxfixture.Fixture
		if fx, err = newFixture(); err == nil {
			dctx, cancel := context.WithTimeout(ctx, cmdTimeout)
			err = fx.Drop(dctx, rest[0])
			cancel()
		}

	case "spend":
		fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
		fs.SetOutput(stderr)
		maxUSD := fs.Float64("max-usd", 0, "the month's usage limit in US dollars, more than 0")
		if fs.Parse(rest) != nil || fs.NArg() != 0 {
			return 2
		}
		if !(*maxUSD > 0) { // Also rejects NaN.
			fmt.Fprint(stderr, usage)
			return 2
		}
		var fx *dbxfixture.Fixture
		if fx, err = newFixture(); err == nil {
			sctx, cancel := context.WithTimeout(ctx, cmdTimeout)
			var spend dbxfixture.Spend
			spend, err = fx.MonthSpend(sctx)
			cancel()
			var status string
			if err == nil {
				status, err = spendStatus(stderr, spend, *maxUSD)
			}
			if err == nil {
				fmt.Fprintln(stdout, status)
			}
		}

	case "failures":
		if len(rest) != 1 {
			fmt.Fprint(stderr, usage)
			return 2
		}
		err = writeFailures(stdout, rest[0])

	default:
		fmt.Fprint(stderr, usage)
		return 2
	}

	if err != nil {
		fmt.Fprintln(stderr, "dbxfixture:", dbxfixture.RedactForLog(err))
		return 1
	}
	return 0
}

// checkEnv validates the envar. A blank envar is an error here, unlike in
// the tests, which skip: CI calls this, and there a blank envar means the
// secret is missing.
func checkEnv(ci bool) error {
	val := os.Getenv(dbxfixture.EnvVar)
	if strings.TrimSpace(val) == "" {
		return errz.Errorf("envar {%s} is not set", dbxfixture.EnvVar)
	}
	if ci && val != strings.TrimSpace(val) {
		return errz.Errorf("envar {%s} has leading or trailing whitespace", dbxfixture.EnvVar)
	}
	if ci && strings.ContainsAny(val, "?#") {
		return errz.Errorf("envar {%s} must have no query string or fragment in CI", dbxfixture.EnvVar)
	}
	cfg, err := dbxfixture.ParseLocation(val)
	if err != nil {
		return err
	}
	if ci && cfg.HasQuery() {
		return errz.Errorf("envar {%s} must have no query string in CI", dbxfixture.EnvVar)
	}
	if ci {
		// The workflow masks the text between this prefix and the "@". It
		// must be exactly the token the client sends, so the prefix must be
		// lowercase and the token not percent-encoded.
		rest, ok := strings.CutPrefix(val, maskPrefix)
		if raw, _, _ := strings.Cut(rest, "@"); !ok || raw != cfg.Token {
			return errz.Errorf("envar {%s} must begin with %s and hold the token unencoded in CI",
				dbxfixture.EnvVar, maskPrefix)
		}
	}
	return nil
}

// spendStatus returns "over" if spend has reached maxUSD, else "under". If
// some of the usage has no price, the total could be too low, so it returns an
// error instead of "under". It still returns "over" if the usage that has a
// price is enough, and reports the rest to stderr.
func spendStatus(stderr io.Writer, spend dbxfixture.Spend, maxUSD float64) (string, error) {
	var err error
	if spend.Unpriced != 0 {
		err = errz.Errorf("%d usage records have no price: %s", spend.Unpriced, spend.UnpricedSKUs)
	}
	if spend.USD >= maxUSD {
		if err != nil {
			fmt.Fprintln(stderr, "dbxfixture:", dbxfixture.RedactForLog(err))
		}
		return "over", nil
	}
	if err != nil {
		return "", err
	}
	return "under", nil
}

// writeFailures prints the failed tests in the "go test -json" output in
// file. Without a valid envar, it prints names and times only, and returns
// the envar's error, if any.
func writeFailures(stdout io.Writer, file string) error {
	f, err := os.Open(file) //nolint:gosec // The path is the user's own argument.
	if err != nil {
		return errz.Err(err)
	}
	defer f.Close()

	cfg, _, cfgErr := dbxfixture.LoadConfig()
	if err = dbxfixture.WriteFailures(stdout, f, cfg); err != nil {
		return err
	}
	return cfgErr
}

// newFixture returns a fixture for the configured workspace.
func newFixture() (*dbxfixture.Fixture, error) {
	cfg, skip, err := dbxfixture.LoadConfig()
	if err != nil {
		return nil, err
	}
	if skip != "" {
		return nil, errz.New(skip)
	}
	return dbxfixture.New(cfg)
}
