package bqfixture

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"google.golang.org/api/option"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/source/location"
)

// EnvVar is the envar that holds the location that the fixture uses. The
// package docs describe its forms.
const EnvVar = "SQ_TEST_SRC__SAKILA_BQ"

// envCredentials is the envar that names a Google credentials file.
const envCredentials = "GOOGLE_APPLICATION_CREDENTIALS" //nolint:gosec // The name of an envar.

// runPrefix starts the name of a run dataset.
const runPrefix = "sq_test_run_"

var (
	// datasetRe matches the only dataset names that the fixture ever touches.
	datasetRe = regexp.MustCompile(`^sq_test_[a-z0-9_]{1,100}$`)

	// envDatasetRe matches the dataset names that the envar can have.
	envDatasetRe = regexp.MustCompile(`^sq_test_(run|dev)_[a-z0-9_]{1,100}$`)

	runDatasetRe = regexp.MustCompile(`^` + runPrefix + `[a-z0-9_]{1,100}$`)
)

// IsRunDataset reports whether name is a run dataset: one that a single test
// run builds and owns, and that a sweep deletes. Any other dataset is reused
// by later runs, and tests must not write to it.
func IsRunDataset(name string) bool {
	return runDatasetRe.MatchString(name)
}

// Config is the content of the envar.
type Config struct {
	// Location is sq's location for the fixture's dataset.
	Location string

	// Project holds the dataset.
	Project string

	// BillingProject runs and pays for the jobs. It defaults to Project.
	BillingProject string

	// Dataset is the dataset that the envar names, or else this test run's.
	Dataset string

	// CredentialsFile is the path to a Google credentials file.
	CredentialsFile string
}

// LoadConfig returns the content of the envar. If the envar is unset or blank,
// it returns a skipReason and no error, because the BigQuery tests are opt-in.
// It's an error if the envar is malformed, or if there's no credentials file,
// since the default Google login could be any account.
func LoadConfig() (cfg *Config, skipReason string, err error) {
	loc := strings.TrimSpace(os.Getenv(EnvVar))
	if loc == "" {
		return nil, fmt.Sprintf("envar {%s} is not set", EnvVar), nil
	}

	if cfg, err = parseLocation(loc); err != nil {
		return nil, "", errz.Wrapf(err, "envar {%s}", EnvVar)
	}
	if cfg.CredentialsFile == "" {
		cfg.CredentialsFile = os.Getenv(envCredentials)
	}
	if cfg.CredentialsFile == "" {
		return nil, "", errz.Errorf("envar {%s} has no credentials_file, and envar {%s} is not set: "+
			"the default Google login isn't used", EnvVar, envCredentials)
	}
	return cfg, "", nil
}

// parseLocation parses loc, whose dataset is optional.
func parseLocation(loc string) (*Config, error) {
	base, query, hasQuery := strings.Cut(loc, "?")
	if _, rest, _ := strings.Cut(base, "://"); !strings.Contains(rest, "/") {
		loc = base + "/" + thisRunDataset()
		if hasQuery {
			loc += "?" + query
		}
	}

	project, dataset, query, err := location.SplitBigQuery(loc)
	if err != nil {
		return nil, err
	}
	if !envDatasetRe.MatchString(dataset) {
		return nil, errz.Errorf("invalid fixture dataset name {%s}: must match %s", dataset, envDatasetRe)
	}

	cfg := &Config{Location: loc, Project: project, BillingProject: project, Dataset: dataset}
	params, err := url.ParseQuery(query)
	if err != nil {
		return nil, errz.New("invalid query params")
	}
	for name, vals := range params {
		if len(vals) != 1 || vals[0] == "" {
			return nil, errz.New("empty or repeated param")
		}
		switch name {
		case "billing_project":
			cfg.BillingProject = vals[0]
		case "credentials_file":
			cfg.CredentialsFile = vals[0]
		default:
			return nil, errz.New("unknown param")
		}
	}
	return cfg, nil
}

// credentials returns the options that make a client use the credentials file,
// and never the default login. The error has no part of the file's content.
func (c *Config) credentials() ([]option.ClientOption, error) {
	if _, err := os.ReadFile(c.CredentialsFile); err != nil {
		return nil, errz.Wrap(err, "credentials file")
	}
	//nolint:staticcheck // Deprecated because of files from others. This one is the tester's own.
	return []option.ClientOption{option.WithCredentialsFile(c.CredentialsFile)}, nil
}

// processStart is when this process started, approximately.
var processStart = time.Now()

// thisRunDataset returns the name of the dataset for this "go test"
// invocation, whose test processes all get the same name.
func thisRunDataset() string {
	host, _ := os.Hostname()
	sum := sha256.Sum256([]byte(host))
	exe, _ := os.Executable()
	return runDatasetName(hex.EncodeToString(sum[:])[:8], exe, os.Getpid(), processStart)
}

// goTestRe matches the path of a test binary that "go test" built, which is
// go-build<N>/b<NNN>/<pkg>.test. The number N identifies the invocation.
var goTestRe = regexp.MustCompile(`[/\\]go-build(\d+)[/\\]b\d+[/\\][^/\\]+$`)

// runDatasetName returns sq_test_run_<host>_<runid>. A binary that "go test"
// didn't build and run in one step gets a run ID of its own, with the start
// time, because PIDs recur.
func runDatasetName(host, exe string, pid int, start time.Time) string {
	runID := "p" + strconv.Itoa(pid) + "t" + strconv.FormatInt(start.Unix(), 10)
	if m := goTestRe.FindStringSubmatch(exe); m != nil {
		runID = m[1]
	}
	return runPrefix + host + "_" + runID
}
