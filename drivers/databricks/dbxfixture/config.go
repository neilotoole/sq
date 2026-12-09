package dbxfixture

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// EnvVar is the envar that holds the Databricks location used by the
// fixture, in sq's canonical form: "databricks://" followed by the
// databricks-sql-go DSN, for example:
//
//	databricks://token:<PAT>@<host>:443/sql/1.0/warehouses/<id>[?catalog=<name>]
const EnvVar = "SQ_TEST_SRC__SAKILA_DBX"

// Schema is the name of the schema holding Sakila in every fixture catalog.
const Schema = "sakila"

const (
	scheme         = "databricks"
	redactedToken  = "xxxxx"
	catalogPrefix  = "sq_test_"
	runCatalogPref = "sq_test_run_"
)

// catalogNameRe is the rule every catalog name must satisfy before the
// fixture uses it in SQL, in a REST path, or in a lock file name.
var catalogNameRe = regexp.MustCompile(`^sq_test_[a-z0-9_]{1,100}$`)

// goBuildRe matches the per-invocation build directory that "go test" runs
// test binaries from, with either path separator.
var goBuildRe = regexp.MustCompile(`[/\\]go-build(\d+)[/\\]`)

// Config is a parsed SQ_TEST_SRC__SAKILA_DBX location.
type Config struct {
	u *url.URL

	// Host is the workspace host, without port.
	Host string

	// Token is the personal access token.
	Token string

	// HTTPPath is the SQL warehouse's HTTP path, for example
	// /sql/1.0/warehouses/abc123.
	HTTPPath string

	// WarehouseID is the last segment of HTTPPath.
	WarehouseID string

	// Catalog is the catalog named by the location's catalog query
	// parameter, or empty if there is none.
	Catalog string
}

// ParseLocation parses loc, which must be a Databricks location in sq's
// canonical form, using a personal access token and a SQL warehouse. The
// returned error never contains the token.
func ParseLocation(loc string) (*Config, error) {
	loc = strings.TrimSpace(loc)
	u, err := url.Parse(loc)
	if err != nil {
		// url.Error embeds the raw input, which carries the token.
		return nil, errz.Errorf("invalid Databricks location: not a URL")
	}

	c := &Config{u: u}
	if u.Scheme != scheme {
		return nil, errz.Errorf("invalid Databricks location: scheme must be %q: %s", scheme, c)
	}
	if u.Fragment != "" || strings.Contains(loc, "#") {
		return nil, errz.Errorf("invalid Databricks location: has a fragment: %s", c)
	}
	if u.User == nil || u.User.Username() != "token" {
		return nil, errz.Errorf("invalid Databricks location: user must be %q: %s", "token", c)
	}
	c.Token, _ = u.User.Password()
	if c.Token == "" {
		return nil, errz.Errorf("invalid Databricks location: no access token: %s", c)
	}
	c.Host = u.Hostname()
	if c.Host == "" {
		return nil, errz.Errorf("invalid Databricks location: no host: %s", c)
	}
	if u.Port() == "" {
		return nil, errz.Errorf("invalid Databricks location: no port: %s", c)
	}
	if _, err = strconv.Atoi(u.Port()); err != nil {
		return nil, errz.Errorf("invalid Databricks location: invalid port: %s", c)
	}

	c.HTTPPath = u.Path
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) != 4 || segs[0] != "sql" || segs[1] != "1.0" ||
		(segs[2] != "warehouses" && segs[2] != "endpoints") || segs[3] == "" {
		return nil, errz.Errorf(
			"invalid Databricks location: path must be /sql/1.0/warehouses/<id>: %s", c,
		)
	}
	c.WarehouseID = segs[3]

	if c.Catalog = u.Query().Get("catalog"); c.Catalog != "" {
		if err = ValidateCatalogName(c.Catalog); err != nil {
			return nil, err
		}
	}

	return c, nil
}

// LoadConfig parses envar SQ_TEST_SRC__SAKILA_DBX. If the envar is unset or
// blank, it returns a non-empty skipReason and a nil error: the Databricks
// tests are opt-in. If the envar is set but malformed, it returns an error.
func LoadConfig() (cfg *Config, skipReason string, err error) {
	val, ok := os.LookupEnv(EnvVar)
	if !ok || strings.TrimSpace(val) == "" {
		return nil, fmt.Sprintf("envar {%s} is not set", EnvVar), nil
	}

	cfg, err = ParseLocation(val)
	if err != nil {
		return nil, "", errz.Wrapf(err, "envar {%s}", EnvVar)
	}
	return cfg, "", nil
}

// DriverDSN returns the databricks-sql-go DSN for c: the location without
// its "databricks://" prefix, with query parameters catalog and schema set
// to the given values (replacing any existing ones), and any other query
// parameters kept.
func (c *Config) DriverDSN(catalog, schema string) string {
	u := *c.u
	q := u.Query()
	q.Set("catalog", catalog)
	q.Set("schema", schema)
	u.RawQuery = q.Encode()
	u.ForceQuery = false
	return strings.TrimPrefix(u.String(), scheme+"://")
}

// HasQuery reports whether the location has a query string, including a
// bare "?" with no parameters.
func (c *Config) HasQuery() bool {
	return c.u.RawQuery != "" || c.u.ForceQuery
}

// Redact returns s with the access token replaced.
func (c *Config) Redact(s string) string {
	if c == nil || c.Token == "" {
		return s
	}
	return strings.ReplaceAll(s, c.Token, redactedToken)
}

// String returns the location with the access token redacted.
func (c *Config) String() string {
	if c == nil || c.u == nil {
		return ""
	}
	u := *c.u
	if u.User != nil {
		if _, ok := u.User.Password(); ok {
			u.User = url.UserPassword(u.User.Username(), redactedToken)
		}
	}
	return c.Redact(u.String())
}

// ValidateCatalogName returns an error unless name matches the naming rule
// for fixture catalogs: ^sq_test_[a-z0-9_]{1,100}$.
func ValidateCatalogName(name string) error {
	if !catalogNameRe.MatchString(name) {
		return errz.Errorf("invalid fixture catalog name {%s}: must match %s",
			name, catalogNameRe.String())
	}
	return nil
}

// hostHash returns the first 8 hex characters of the SHA-256 of the host
// name.
func hostHash() string {
	host, _ := os.Hostname()
	sum := sha256.Sum256([]byte(host))
	return hex.EncodeToString(sum[:])[:8]
}

// RunCatalogName returns the catalog name for this "go test" invocation:
// sq_test_run_<host>_<runid>, where <runid> identifies the invocation's
// build directory. Test binaries of one invocation share it.
func RunCatalogName() string {
	exe, _ := os.Executable()
	return runCatalogName(hostHash(), exe, os.Getpid())
}

// runCatalogName returns sq_test_run_<host8>_<runid>, where <runid> is the
// N of the go-build<N> directory in exePath, or pid if exePath is not in
// such a directory (for example, a binary built with "go test -c").
func runCatalogName(host8, exePath string, pid int) string {
	runID := strconv.Itoa(pid)
	if m := goBuildRe.FindStringSubmatch(exePath); m != nil {
		runID = m[1]
	}
	return runCatalogPref + host8 + "_" + runID
}

// Redact returns err with the access token from envar
// SQ_TEST_SRC__SAKILA_DBX replaced, if the envar is configured. The
// returned error wraps err, so errors.Is and errors.As still work. A nil
// err returns nil.
func Redact(err error) error {
	if err == nil {
		return nil
	}
	cfg, _, _ := LoadConfig()
	if cfg == nil || !strings.Contains(err.Error(), cfg.Token) {
		return err
	}
	return &redactedError{err: err, msg: cfg.Redact(err.Error())}
}

// redactedError is an error whose message has the token redacted, and which
// wraps the original error.
type redactedError struct {
	err error
	msg string
}

func (e *redactedError) Error() string { return e.msg }

func (e *redactedError) Unwrap() error { return e.err }
