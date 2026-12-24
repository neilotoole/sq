package databricks

import (
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/secret"
)

const locPrefix = "databricks://"

// patUser is the only accepted userinfo user: the PAT is its password.
const patUser = "token"

// paramValidator reports whether a (non-empty) parameter value is valid.
type paramValidator func(v string) bool

func validBool(v string) bool {
	_, err := strconv.ParseBool(v)
	return err == nil
}

func validNonNegInt(v string) bool {
	n, err := strconv.Atoi(v)
	return err == nil && n >= 0
}

// maxTimeoutSeconds is the largest timeout, in seconds, that the driver
// accepts: a larger one overflows time.Duration.
const maxTimeoutSeconds = math.MaxInt64 / int64(time.Second)

func validTimeout(v string) bool {
	n, err := strconv.ParseInt(v, 10, 64)
	return err == nil && n >= 0 && n <= maxTimeoutSeconds
}

func validDuration(v string) bool {
	_, err := time.ParseDuration(v)
	return err == nil
}

func validAny(string) bool { return true }

// validTimezone accepts a time zone that time.LoadLocation, which the driver
// uses, accepts.
func validTimezone(v string) bool {
	_, err := time.LoadLocation(v)
	return err == nil
}

// allowedParams is the allowlist of location query parameters, mapping each
// exact key to its value validator. The keys are the ones the driver extracts
// for PAT auth, plus the supported session settings. Key "timezone" is also
// matched case-insensitively, see isTimezoneKey.
var allowedParams = map[string]paramValidator{
	"catalog":                  validAny,
	"schema":                   validAny,
	"timeout":                  validTimeout,
	"maxRows":                  validNonNegInt,
	"userAgentEntry":           validAny,
	"useCloudFetch":            validBool,
	"maxDownloadThreads":       validNonNegInt,
	"enableTelemetry":          validBool,
	"telemetry_flush_interval": validDuration,
	"useArrowNativeDecimal":    validBool,
	"enableMetricViewMetadata": validBool,

	// Session settings.
	"timezone":          validTimezone,
	"ansi_mode":         validBool,
	"statement_timeout": validNonNegInt,
	"use_cached_result": validBool,
	"query_tags":        validAny,
}

// paramValues are the values shell completion offers for the allowlisted
// params that take a fixed set of values.
var paramValues = map[string][]string{
	"useCloudFetch":            {"true", "false"},
	"enableTelemetry":          {"false", "true"},
	"useArrowNativeDecimal":    {"true", "false"},
	"enableMetricViewMetadata": {"true", "false"},
	"ansi_mode":                {"true", "false"},
	"use_cached_result":        {"true", "false"},
}

// authParams are the driver's other auth keys. Only PAT auth is supported.
var authParams = map[string]struct{}{
	"authType":     {},
	"clientId":     {},
	"clientID":     {},
	"clientSecret": {},
	"accessToken":  {},
}

// rejectedParams are keys sq rejects outright: the kernel switch, and keys
// that are kernel-only, ignored by the Thrift path, or carried elsewhere.
var rejectedParams = map[string]struct{}{
	"useKernel":               {},
	"warehouseId":             {},
	"tokenCache":              {},
	"enableGeoSpatialSupport": {},
	"o":                       {},
}

func isTimezoneKey(k string) bool { return strings.EqualFold(k, "timezone") }

// buildDSN returns the databricks-sql-go DSN for the sq location loc: loc
// without its "databricks://" prefix, after validateLocation. Unless loc sets
// them, the DSN sets enableTelemetry to false and userAgentEntry to "sq".
// It always sets ansi_mode, normalized to "true" or "false": from
// OptAnsiMode if o sets it, else from the location, else "true". A non-empty
// catalog or schema overrides the location's own, and a catalog without a
// schema drops the location's schema, so the server uses the catalog's
// default schema. The returned error never includes any part of the
// location.
func buildDSN(loc, catalog, schema string, o options.Options) (string, error) {
	u, q, err := parseLocation(loc, true)
	if err != nil {
		return "", err
	}

	if !q.Has("enableTelemetry") {
		q.Set("enableTelemetry", "false")
	}
	if !q.Has("userAgentEntry") {
		q.Set("userAgentEntry", "sq")
	}
	q.Set("ansi_mode", strconv.FormatBool(ansiMode(q, o)))
	if catalog != "" {
		q.Set("catalog", catalog)
		if schema == "" {
			// A catalog without a schema, as from --src.schema=CATALOG.,
			// means the catalog's default schema, so the location's own
			// schema, which belongs to its own catalog, doesn't apply.
			q.Del("schema")
		}
	}
	if schema != "" {
		q.Set("schema", schema)
	}

	u.RawQuery = q.Encode()
	return strings.TrimPrefix(u.String(), locPrefix), nil
}

// ansiMode returns the ansi_mode session setting for a location with query
// values q and options o. An OptAnsiMode set in o, at any level, wins over
// the location's ansi_mode parameter, which wins over the default, true. A
// null value in o, as from a hand-edited config, counts as not set. o is
// already merged, so a null at one level hides a value set at a lower level.
// The location's value is already validated as a boolean.
func ansiMode(q url.Values, o options.Options) bool {
	if OptAnsiMode.IsSet(o) && o[OptAnsiMode.Key()] != nil {
		return OptAnsiMode.Get(o)
	}
	if v := q.Get("ansi_mode"); v != "" {
		b, err := strconv.ParseBool(v)
		if err == nil {
			return b
		}
	}
	return true
}

// validateLocation checks the structure of loc (including a numeric port),
// its query parameters against the allowlist, and its auth form (a PAT in
// userinfo). The returned error never includes any part of the location.
func validateLocation(loc string) error {
	_, _, err := parseLocation(loc, true)
	return err
}

// parseLocation validates loc and returns its parsed URL and its normalized
// query values (key "timezone" is normalized to lowercase). If checkPort is
// false, the port isn't checked.
func parseLocation(loc string, checkPort bool) (*url.URL, url.Values, error) {
	if !strings.HasPrefix(loc, locPrefix) {
		return nil, nil, errz.Errorf("databricks: location doesn't start with %q", locPrefix)
	}

	u, err := url.Parse(loc)
	if err != nil {
		return nil, nil, errz.New("databricks: invalid location")
	}
	if u.Host == "" || u.Fragment != "" || u.Opaque != "" {
		return nil, nil, errz.New("databricks: invalid location")
	}
	if checkPort {
		if u.Port() == "" {
			return nil, nil, errz.New("databricks: location has no port")
		}
		if _, err = strconv.Atoi(u.Port()); err != nil {
			return nil, nil, errz.New("databricks: location has an invalid port")
		}
	}

	q, err := parseQuery(u.RawQuery)
	if err != nil {
		return nil, nil, err
	}

	if u.User == nil {
		return nil, nil, errz.New("databricks: location has no personal access token")
	}
	if u.User.Username() != patUser {
		return nil, nil, errz.Errorf("databricks: userinfo user must be %q", patUser)
	}
	if pw, _ := u.User.Password(); pw == "" {
		return nil, nil, errz.New("databricks: location has no personal access token")
	}

	return u, q, nil
}

// parseQuery strictly parses and validates the raw query rawQuery.
func parseQuery(rawQuery string) (url.Values, error) {
	q := make(url.Values)
	if rawQuery == "" {
		return q, nil
	}

	for _, pair := range strings.Split(rawQuery, "&") {
		rawK, rawV, ok := strings.Cut(pair, "=")
		if !ok {
			return nil, errz.New("databricks: malformed parameter")
		}
		k, err := url.QueryUnescape(rawK)
		if err != nil {
			return nil, errz.New("databricks: malformed parameter")
		}
		v, err := url.QueryUnescape(rawV)
		if err != nil {
			return nil, errz.New("databricks: malformed parameter")
		}

		if _, ok = authParams[k]; ok {
			return nil, errz.Errorf("databricks: parameter %s isn't supported: "+
				"only personal access token (PAT) authentication is supported", k)
		}
		if _, ok = rejectedParams[k]; ok {
			return nil, errz.Errorf("databricks: parameter %s isn't supported", k)
		}

		if isTimezoneKey(k) {
			k = "timezone"
		}
		validate, ok := allowedParams[k]
		if !ok {
			return nil, errz.New("databricks: unknown parameter")
		}
		if v == "" {
			return nil, errz.Errorf("databricks: parameter %s has an empty value", k)
		}
		if !validate(v) {
			return nil, errz.Errorf("databricks: parameter %s has an invalid value", k)
		}
		if q.Has(k) {
			return nil, errz.Errorf("databricks: parameter %s is duplicated", k)
		}
		q.Set(k, v)
	}

	return q, nil
}

// validateTemplate validates loc, which may contain secret placeholders.
// A location that is solely a placeholder (with or without the scheme prefix)
// is deferred to connect. Otherwise each placeholder is replaced by "x" and
// the result is validated, except that a placeholder in the query is an error.
func validateTemplate(loc string) error {
	refs, err := secret.ExtractRefs(loc)
	if err != nil {
		return errz.New("databricks: invalid placeholder in location")
	}
	if len(refs) == 0 {
		return validateLocation(loc)
	}

	if len(refs) == 1 {
		stripped, rerr := secret.ReplaceRefs(strings.TrimPrefix(loc, locPrefix),
			func(int, secret.Ref) string { return "" })
		if rerr == nil && stripped == "" {
			return nil
		}
	}

	if _, query, ok := strings.Cut(loc, "?"); ok {
		qrefs, qerr := secret.ExtractRefs(query)
		if qerr != nil || len(qrefs) > 0 {
			return errz.New("databricks: placeholder in a query parameter isn't supported")
		}
	}

	replaced, err := secret.ReplaceRefs(loc, func(int, secret.Ref) string { return "x" })
	if err != nil {
		return errz.New("databricks: invalid placeholder in location")
	}
	// A placeholder in the host may carry the port, which is then checked at
	// connect.
	_, _, err = parseLocation(replaced, !hostPortHasRef(loc))
	return err
}

// hostPortHasRef reports whether the host and port of loc, the part of its
// authority after any userinfo, contain a secret placeholder.
func hostPortHasRef(loc string) bool {
	authority := strings.TrimPrefix(loc, locPrefix)
	if i := strings.IndexAny(authority, "/?#"); i >= 0 {
		authority = authority[:i]
	}
	hostPort := authority
	if i := strings.LastIndexByte(authority, '@'); i >= 0 {
		hostPort = authority[i+1:]
	}
	refs, err := secret.ExtractRefs(hostPort)
	return err != nil || len(refs) > 0
}
