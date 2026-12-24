package dbxfixture

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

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

// IsRunCatalog reports whether name is a run catalog: a catalog that a single
// test run builds and owns, which the sweep deletes. These are the catalogs
// Ensure names itself, and those CI names explicitly. Any other catalog, such
// as a developer's pinned catalog, is reused across runs, and tests must not
// write to it.
func IsRunCatalog(name string) bool {
	return strings.HasPrefix(name, runCatalogPref)
}

// catalogNameRe is the rule every catalog name must satisfy before the
// fixture uses it in SQL, in a REST path, or in a lock file name.
var catalogNameRe = regexp.MustCompile(`^sq_test_[a-z0-9_]{1,100}$`)

// ciRunCatalogRe matches the run catalog names CI passes explicitly:
// sq_test_run_gh<run_id>_<run_attempt>.
var ciRunCatalogRe = regexp.MustCompile(`^sq_test_run_gh\d+_\d+$`)

// goBuildRe matches a path segment that is the per-invocation build
// directory "go test" runs test binaries from.
var goBuildRe = regexp.MustCompile(`^go-build(\d+)$`)

// workDirRe matches the per-package work directory that "go test" and
// "go run" create inside the go-build<N> directory.
var workDirRe = regexp.MustCompile(`^b\d+$`)

// Config is a parsed SQ_TEST_SRC__SAKILA_DBX location.
type Config struct {
	u *url.URL

	// Host is the workspace host, without port.
	Host string

	// Port is the workspace port, for example "443".
	Port string

	// Token is the personal access token.
	Token string

	// HTTPPath is the SQL warehouse's HTTP path, for example
	// /sql/1.0/warehouses/abc123.
	HTTPPath string

	// WarehouseID is the last segment of HTTPPath, without the encoded
	// "?o=<workspace-id>" routing suffix, if any, that sq add writes into
	// the path.
	WarehouseID string

	// Catalog is the catalog named by the location's catalog query
	// parameter, or empty if there is none.
	Catalog string
}

// ParseLocation parses loc, which must be a Databricks location in sq's
// canonical form, using a personal access token and a SQL warehouse. The
// returned error never contains the token: it states what is wrong, without
// echoing the location, since a malformed location may not parse into parts
// that redaction could find.
func ParseLocation(loc string) (*Config, error) {
	invalid := func(reason string) error {
		return errz.New("invalid Databricks location: " + reason)
	}

	loc = strings.TrimSpace(loc)
	u, err := url.Parse(loc)
	if err != nil {
		// url.Error embeds the raw input, which carries the token.
		return nil, invalid("not a URL")
	}

	c := &Config{u: u}
	switch {
	case u.Scheme != scheme:
		return nil, invalid("scheme must be " + scheme + "://")
	case u.Opaque != "":
		return nil, invalid("must be of the form " + scheme + "://token:<token>@<host>:<port>/<path>")
	case u.Fragment != "" || strings.Contains(loc, "#"):
		return nil, invalid("has a fragment")
	case u.User == nil || u.User.Username() != "token":
		return nil, invalid("user must be \"token\"")
	}
	c.Token, _ = u.User.Password()
	c.Host = u.Hostname()
	switch {
	case c.Token == "":
		return nil, invalid("no access token")
	case c.Host == "":
		return nil, invalid("no host")
	case u.Port() == "":
		return nil, invalid("no port")
	}
	if _, err = strconv.Atoi(u.Port()); err != nil {
		return nil, invalid("invalid port")
	}
	c.Port = u.Port()

	c.HTTPPath = u.Path
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) != 4 || segs[0] != "sql" || segs[1] != "1.0" ||
		(segs[2] != "warehouses" && segs[2] != "endpoints") || segs[3] == "" {
		return nil, invalid("path must be /sql/1.0/warehouses/<id>")
	}
	// The decoded path carries the routing suffix as "?o=<workspace-id>";
	// the REST API takes the bare warehouse ID.
	c.WarehouseID, _, _ = strings.Cut(segs[3], "?o=")
	if c.WarehouseID == "" {
		return nil, invalid("path must be /sql/1.0/warehouses/<id>")
	}

	// URL.Query silently drops malformed pairs, which would turn a mistyped
	// pinned catalog into a per-run catalog.
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, invalid("malformed query string")
	}
	if vals, ok := q["catalog"]; ok {
		if len(vals) != 1 || vals[0] == "" {
			return nil, invalid("catalog must be given once, and not be empty")
		}
		c.Catalog = vals[0]
		if err = validatePinnedCatalog(c.Catalog); err != nil {
			return nil, errz.New(c.Redact(err.Error()))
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

// Redact returns s with the access token replaced, in its decoded form, its
// URL path- and query-escaped forms, and the form URL userinfo serializes it
// in.
func (c *Config) Redact(s string) string {
	if c == nil || c.Token == "" {
		return s
	}
	forms := []string{
		c.Token,
		url.PathEscape(c.Token),
		url.QueryEscape(c.Token),
		strings.TrimPrefix(url.UserPassword("u", c.Token).String(), "u:"),
	}
	for _, form := range forms {
		s = strings.ReplaceAll(s, form, redactedToken)
	}
	return s
}

// containsToken reports whether s contains the access token in any form
// that Redact replaces.
func (c *Config) containsToken(s string) bool {
	return c != nil && c.Token != "" && c.Redact(s) != s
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

// GoString returns the location with the access token redacted, so that %#v
// never prints the token.
func (c *Config) GoString() string {
	return c.String()
}

// LogValue implements slog.LogValuer, logging the location with the access
// token redacted.
func (c *Config) LogValue() slog.Value {
	return slog.StringValue(c.String())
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

// validatePinnedCatalog validates a catalog named explicitly in the
// location. Besides the naming rule, the sq_test_run_ prefix is reserved
// for run catalogs, which the sweep deletes: an explicit name may use it
// only in CI's form, sq_test_run_gh<run_id>_<run_attempt>, which is unique
// per CI run. Any other pinned name must sit outside the sweep's namespace.
func validatePinnedCatalog(name string) error {
	if err := ValidateCatalogName(name); err != nil {
		return err
	}
	if IsRunCatalog(name) && !ciRunCatalogRe.MatchString(name) {
		return errz.Errorf("invalid pinned catalog name {%s}: prefix %s is reserved for run catalogs",
			name, runCatalogPref)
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

// processStart is when this process started, approximately.
var processStart = time.Now()

// RunCatalogName returns the catalog name for this "go test" invocation:
// sq_test_run_<host>_<runid>, where <runid> identifies the invocation's
// build directory. Test binaries of one invocation share it. Run names are
// never reused.
func RunCatalogName() string {
	exe, _ := os.Executable()
	return runCatalogName(hostHash(), exe, os.Getpid(), processStart)
}

// runCatalogName returns sq_test_run_<host8>_<runid>, where <runid> is the
// N of the go-build<N> work directory that "go test" runs exePath from, or
// p<pid>t<unix start> if exePath is not in that layout (for example, a
// binary built with "go test -c", or a cached "go run" binary), since PIDs
// recur.
func runCatalogName(host8, exePath string, pid int, start time.Time) string {
	// go test runs a binary from $WORK/b<NNN>/, where $WORK is a
	// go-build<N> directory; an uncached go run runs one from
	// $WORK/b<NNN>/exe/ (a cached one runs from the build cache, and gets a
	// per-process name). Matching only those exact layouts rules out a
	// binary saved somewhere under a directory named go-build<N>, such as
	// one built with "go test -c -o", and an enclosing go-build<N>, such as
	// a GOTMPDIR.
	segs := strings.FieldsFunc(exePath, func(r rune) bool { return r == '/' || r == '\\' })
	dir := segs[:max(len(segs)-1, 0)] // The binary's directories.
	if n := len(dir); n > 0 && dir[n-1] == "exe" {
		dir = dir[:n-1]
	}
	if n := len(dir); n >= 2 && workDirRe.MatchString(dir[n-1]) {
		if m := goBuildRe.FindStringSubmatch(dir[n-2]); m != nil {
			return runCatalogPref + host8 + "_" + m[1]
		}
	}
	return runCatalogPref + host8 + "_p" + strconv.Itoa(pid) + "t" + strconv.FormatInt(start.Unix(), 10)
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
	if !cfg.containsToken(err.Error()) && !cfg.containsToken(fmt.Sprintf("%+v", err)) {
		return err
	}
	return &redactedError{err: err, msg: cfg.Redact(err.Error())}
}

// redactedError is an error whose message has the token redacted, and which
// wraps the original error. It deliberately has no Format method, so every
// fmt verb, including %+v, prints only the redacted message.
type redactedError struct {
	err error
	msg string
}

func (e *redactedError) Error() string { return e.msg }

func (e *redactedError) Unwrap() error { return e.err }
