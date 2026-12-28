// Package location contains functionality related to source location.
package location

// NOTE: This package contains code from several eras. There's a bunch of
// overlap and duplication. It should be consolidated.

import (
	"cmp"
	"fmt"
	"net/netip"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/xo/dburl"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/httpz"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// dbSchemes is a list of known SQL driver schemes.
var dbSchemes = []string{
	"mysql",
	"sqlserver",
	"postgres",
	"sqlite3",
	"rqlite",
	"duckdb",
	"clickhouse",
	"oracle",
	"databricks",
	"cassandra",
	"bigquery",
}

// fileDBSchemes is the set of file-based DB driver schemes whose bare
// "scheme:path" form (no "://") denotes a DSN rather than a file path:
// "sqlite3:f.db", "duckdb:f.db", and the legacy "sqlite:f.db" spelling.
// Network driver schemes (postgres, mysql, etc.) and http/https are
// deliberately absent: they only ever take the "scheme://..." form, which
// isFpath already excludes via its "://" check. Listing them here would
// wrongly exclude a real file whose name begins "postgres:" or "http:"
// (the gh #859 false-exclusion class).
var fileDBSchemes = map[string]bool{
	"sqlite3": true,
	"sqlite":  true,
	"duckdb":  true,
}

// isFileDBScheme reports whether scheme is a file-based DB driver scheme
// whose bare "scheme:path" form isFpath must treat as a DSN, not a file
// path. Matching is case-sensitive, consistent with the rest of the
// location pipeline: IsSQL, Parse, and munging all compare scheme
// prefixes case-sensitively, so an off-case spelling like "SQLITE3:" is
// not a DSN sq recognizes and must be left as an ordinary filename (which
// isFpath then absolutizes).
func isFileDBScheme(scheme string) bool {
	return fileDBSchemes[scheme]
}

// Filename returns the final component of the file/URL path.
func Filename(loc string) (string, error) {
	if IsSQL(loc) {
		return "", errz.Errorf("location is not a file: %s", loc)
	}

	fields, err := Parse(loc)
	if err != nil {
		return "", err
	}

	return fields.Name + fields.Ext, nil
}

// IsSQL returns true if source location loc seems to be
// a DSN for a SQL driver.
func IsSQL(loc string) bool {
	for _, dbScheme := range dbSchemes {
		if strings.HasPrefix(loc, dbScheme+"://") {
			return true
		}
	}

	return false
}

// WithPassword returns the location string with the password
// value set, overriding any existing password. If loc is not a URL
// (e.g. it's a file path), it is returned unmodified.
//
// Returns an error when passw is non-empty but loc has no username
// in its userinfo: producing "scheme://:passw@host/db" is almost
// never intentional, so callers get a clear error instead.
func WithPassword(loc, passw string) (string, error) {
	if _, ok := isFpath(loc); ok {
		return loc, nil
	}

	// These errors don't show loc. It may carry inline credentials, and a
	// password containing "/", "?" or "#" defeats redaction. Nor do they
	// keep url.ParseRequestURI's error, which embeds loc, or that error's
	// cause, which can quote part of it, as in `invalid URL escape "%XY"`.
	// See: https://github.com/neilotoole/sq/issues/1561.
	u, err := url.ParseRequestURI(loc)
	if err != nil {
		return "", errz.New("cannot set password: location is not a valid URL")
	}

	if passw != "" && (u.User == nil || u.User.Username() == "") {
		return "", errz.New("cannot set password: location has no username")
	}

	if passw == "" {
		if u.User == nil {
			return loc, nil
		}
		u.User = url.User(u.User.Username())
	} else {
		u.User = url.UserPassword(u.User.Username(), passw)
	}

	return u.String(), nil
}

// Scheme returns the URL scheme of loc, such as "postgres" or "https",
// for logging a location that hasn't been validated. It returns the text
// before "://" only if that's a scheme sq knows, ignoring case: one of
// the SQL driver schemes, "sqlite", "http" or "https". Otherwise, it
// returns "". Scheme returns no other part of loc, so its result can't
// hold a secret, even one typed where a scheme goes, as in
// "AccessToken123://pw@tcp(host)/db".
//
// See: https://github.com/neilotoole/sq/issues/1561.
func Scheme(loc string) string {
	scheme, _, ok := strings.Cut(loc, "://")
	if !ok {
		return ""
	}
	for _, known := range knownSchemes {
		if strings.EqualFold(scheme, known) {
			return scheme
		}
	}
	return ""
}

// knownSchemes are the URL schemes that Scheme returns.
var knownSchemes = append([]string{"sqlite", "http", "https"}, dbSchemes...)

// HasAmbiguousUserinfo reports whether a URL's apparent host:port could be
// user:password. An unescaped '/', '?' or '#' in the password can put the
// rest of it in the name used for the handle, with the '@' somewhere after it.
// If "@host" is missing altogether, the password is where a port should be.
func HasAmbiguousUserinfo(loc string) bool {
	// Before masking, which hides that a BigQuery project is a placeholder.
	if isUnambiguousBigQuery(loc, nil) {
		return false
	}
	// Ignore delimiters inside a password placeholder such as ${file:/dir/pw}.
	var sentinels []string
	if strings.Contains(loc, "${") {
		// A URL can't contain a NUL.
		const sentinel = "\x00"
		if masked, err := secret.ReplaceRefs(loc, func(int, secret.Ref) string { return sentinel }); err == nil {
			loc, sentinels = masked, []string{sentinel}
		}
	}
	return hasAmbiguousUserinfo(loc, sentinels)
}

// hasAmbiguousUserinfo checks literal text or a template with its placeholders
// masked, or swapped for sentinels.
func hasAmbiguousUserinfo(loc string, sentinels []string) bool {
	scheme, rest, ok := strings.Cut(loc, "://")
	if !ok || scheme == "sqlite3" || scheme == "duckdb" {
		return false
	}

	// A BigQuery location has no userinfo. The colon of a domain-scoped
	// project isn't a password separator, so an '@' in a param's value, as in
	// a credentials_file path, is ordinary data.
	if isUnambiguousBigQuery(loc, sentinels) {
		return false
	}

	authority, tail := rest, ""
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		authority, tail = rest[:end], rest[end:]
	}
	if !strings.Contains(authority, ":") || hasIPv6Host(authority) {
		return false
	}
	// Other text with "://" in it, such as "jdbc:sqlserver://h:1433;user=sa",
	// can have more than a port after the colon.
	isURL := urlSchemePattern.MatchString(scheme) || isOnlySentinels(scheme, sentinels)
	if isURL && !isFileDBScheme(scheme) && !hasPlausiblePorts(authority, sentinels) {
		return true
	}
	// With userinfo already present, both '@' and '%40' are ordinary
	// query data. Still check the path and fragment.
	if strings.Contains(authority, "@") {
		beforeFragment, fragment, _ := strings.Cut(tail, "#")
		p, _, _ := strings.Cut(beforeFragment, "?")
		return containsAtSign(p) || containsAtSign(fragment)
	}
	return containsAtSign(tail)
}

func containsAtSign(s string) bool {
	return strings.Contains(s, "@") || strings.Contains(s, "%40")
}

// hasPlausiblePorts reports whether each port in a URL's authority is empty,
// a number, or a single placeholder. The authority can have several hosts,
// separated by commas. Anything else after a host's first colon could be a
// password, as in "alice:hunter2", even if a port follows it. An IPv6 address
// without brackets isn't valid in a URL, but it isn't a password either.
func hasPlausiblePorts(authority string, sentinels []string) bool {
	hosts := authority[strings.LastIndexByte(authority, '@')+1:]
	for host := range strings.SplitSeq(hosts, ",") {
		if strings.HasPrefix(host, "[") {
			_, after, ok := strings.Cut(host, "]")
			if !ok || (after != "" && after[0] != ':') {
				return false
			}
			host = after
		} else if addr, err := netip.ParseAddr(host); err == nil && addr.Is6() {
			continue
		}
		_, port, _ := strings.Cut(host, ":")
		if slices.Contains(sentinels, port) {
			continue
		}
		// A sentinel can be made of digits too.
		if strings.ContainsFunc(port, func(r rune) bool { return r < '0' || r > '9' }) ||
			slices.ContainsFunc(sentinels, func(sentinel string) bool { return strings.Contains(port, sentinel) }) {
			return false
		}
	}
	return true
}

// A bracketed IPv6 host identifies the host even with userinfo or a port.
func hasIPv6Host(authority string) bool {
	host := authority[strings.LastIndexByte(authority, '@')+1:]
	if !strings.HasPrefix(host, "[") {
		return false
	}
	if strings.HasSuffix(host, "]") {
		addr, err := netip.ParseAddr(host[1 : len(host)-1])
		return err == nil && addr.Is6()
	}
	addrPort, err := netip.ParseAddrPort(host)
	return err == nil && addrPort.Addr().Is6()
}

// Short returns a short location string. For example, the
// base name (data.xlsx) for a file, or for a DSN, user@host[:port]/db.
// A URL with ambiguous userinfo is masked in full.
//
// Locations consisting of a ${scheme:path} placeholder are returned
// verbatim. They aren't filesystem paths or URLs and must not be run
// through filepath.Base/dburl.Parse (which would, for example, slice
// ${file:/abs/path/pg.dsn} down to "pg.dsn}").
//
// A placeholder elsewhere in the location (for example in the password,
// host or port position) gets the same treatment as Redact: it is
// swapped for a digit-only sentinel, which every URL parser accepts, and
// restored afterwards. A placeholder in the password position is dropped
// along with the password (gh1478).
func Short(loc string) string {
	return ShortForDriver(loc, drivertype.None, false)
}

// ShortLiteral is like Short, but for a location that holds literal text
// rather than a placeholder template, such as a location whose
// placeholders have already been resolved. Text shaped like a
// ${scheme:path} placeholder is treated as literal text, so credentials
// in it are masked like any others.
func ShortLiteral(loc string) string {
	return ShortForDriver(loc, drivertype.None, true)
}

// ShortForDriver renders a location using the source driver's connection
// string syntax. Use drivertype.None if the driver is unknown. Set literal
// for a location whose placeholders have already been resolved.
func ShortForDriver(loc string, typ drivertype.Type, literal bool) string {
	if literal {
		return short(loc, typ, nil)
	}
	return withPlaceholdersPreserved(loc, func(s string, sentinels []string) string {
		// A placeholder can supply the URL while the template adds
		// literal query parameters.
		if base, _, _ := strings.Cut(s, "?"); isOnlySentinels(base, sentinels) {
			return maskSecretQueryParams(s, sentinels)
		}
		return short(s, typ, sentinels)
	})
}

// short implements Short and ShortLiteral. If loc's placeholders have
// been swapped for sentinels (see withPlaceholdersPreserved), sentinels
// holds them, so the best-effort fallback can keep a secret value made
// up entirely of placeholders, as Redact does.
func short(loc string, typ drivertype.Type, sentinels []string) string {
	if hasAmbiguousUserinfo(loc, sentinels) {
		return "xxxxx"
	}
	if !IsSQL(loc) {
		// Let's check if it's http
		u, ok := isHTTP(loc)
		if ok {
			name := path.Base(u.Path)
			if name == "" || name == "/" || name == "." {
				// Well, if we don't have a good name from u.Path, we'll
				// fall back to the hostname.
				name = u.Hostname()
			}
			return name
		}

		if !hasURLScheme(loc) {
			if display, ok := shortDSN(loc, typ, sentinels); ok {
				return display
			}
		}

		// A placeholder may supply the scheme or origin. Check native
		// DSNs first because a password can contain a question mark.
		if hasPlaceholderPrefix(loc, sentinels) {
			loc = maskSecretQueryParams(loc, sentinels)
		}

		// It's not an HTTP URL. If it has a scheme separator, it's likely
		// a URL with an unknown driver scheme (not a filepath); redact
		// best-effort rather than mangle it via filepath.Base, which would
		// echo inline credentials like "user:pass@host" verbatim.
		if strings.Contains(loc, "://") {
			return redactBestEffortDisplay(loc, sentinels)
		}

		return shortFileName(filepath.Base(filepath.Clean(loc)))
	}

	// It's a SQL driver.
	//
	// rqlite is a network SQL driver, but xo/dburl doesn't know its
	// scheme, so Parse-ing through dburl returns an error and the
	// fallback would echo inline credentials. Handle it via
	// url.ParseRequestURI here, mirroring the user@host[:port] shape
	// used for the other DSN drivers below.
	if strings.HasPrefix(loc, "rqlite://") || strings.HasPrefix(loc, "databricks://") {
		ru, err := url.ParseRequestURI(loc)
		if err != nil {
			// Couldn't parse; fall back to best-effort credential masking
			// rather than returning loc verbatim.
			return redactBestEffortDisplay(loc, sentinels)
		}
		if ru.Scheme == "databricks" {
			return shortDatabricks(ru)
		}
		sb := strings.Builder{}
		if ru.User != nil && len(ru.User.Username()) > 0 {
			sb.WriteString(ru.User.Username())
			sb.WriteString("@")
		}
		sb.WriteString(ru.Host)
		return sb.String()
	}

	// dburl would take the colon of a domain-scoped BigQuery project to
	// precede a port.
	if strings.HasPrefix(loc, bigQueryPrefix) {
		project, dataset, _, err := splitBigQuery(loc, sentinels)
		if err != nil {
			return redactBestEffortDisplay(loc, sentinels)
		}
		return project + "/" + dataset
	}

	u, err := dburl.Parse(loc)
	if err != nil {
		// dburl rejected the scheme. Don't echo loc verbatim: it may
		// carry inline credentials, which redactBestEffortDisplay
		// masks.
		return redactBestEffortDisplay(loc, sentinels)
	}

	if u.Scheme == "sqlite3" || u.Scheme == "duckdb" {
		// Special handling for file-based DBs (sqlite3, duckdb). u.DSN
		// carries the query string, which may hold secret params (e.g.
		// SQLCipher's _auth_pass); drop it before taking the base name.
		dsn, _, _ := strings.Cut(u.DSN, "?")
		return shortFileName(path.Base(dsn))
	}

	sb := strings.Builder{}
	if u.User != nil && len(u.User.Username()) > 0 {
		sb.WriteString(u.User.Username())
		sb.WriteString("@")
	}

	sb.WriteString(u.Host)
	if u.Path != "" {
		sb.WriteString(u.Path)
		// path contains the db name
		return sb.String()
	}

	// Else path is empty, db name was prob part of params.
	// On any parse failure, fall back to the user@host form already in
	// sb rather than returning loc verbatim: loc may carry inline
	// credentials that must not leak from a display string.
	u2, err := url.ParseRequestURI(loc)
	if err != nil {
		return sb.String()
	}
	vals, err := url.ParseQuery(u2.RawQuery)
	if err != nil {
		return sb.String()
	}

	db := vals.Get("database")
	if db == "" {
		// This can happen for an MSSQL URL, of the form
		// "sqlserver://sq:***@localhost" (without the "?database=db" part).
		return sb.String()
	}

	sb.WriteRune('/')
	sb.WriteString(db)
	return sb.String()
}

// shortFileName masks credential-shaped text in a file's base name for
// display. The mask only runs when the name actually contains a
// credential-shaped byte ('@' or '='), so ordinary filenames skip the
// regex entirely. This keeps the common Short() path cheap while still
// masking a pathological name that embeds userinfo, e.g. "user:pw@x.db".
func shortFileName(name string) string {
	if strings.ContainsAny(name, "@=") {
		// A file name has no query, so redactBestEffortDisplay's query masking
		// doesn't apply: it would turn "report;token=summary.csv" into
		// "report;token=xxxxx".
		spans := append(redactRawUserinfoSpans(name), redactRawDSNPasswordSpans(name)...)
		return maskSpans(name, spans)
	}
	return name
}

// Fields is a parsed representation of a source location.
type Fields struct {
	// Loc is the original unparsed location value.
	Loc string

	// DriverType is the associated source driver type, which may
	// be empty until later determination.
	DriverType drivertype.Type

	// Scheme is the original location Scheme.
	Scheme string

	// User is the username, if applicable.
	User string

	// Pass is the password, if applicable.
	Pass string

	// Hostname is the Hostname, if applicable.
	Hostname string

	// Name is the "source Name", e.g. "sakila". Typically this
	// is the database Name, but for a file location such
	// as "/path/to/things.xlsx" it would be "things".
	Name string

	// Ext is the file extension, if applicable.
	Ext string

	// DSN is the connection "data source Name" that can be used in a
	// call to sql.Open. Empty for non-SQL locations.
	DSN string

	// Port is the Port number or 0 if not applicable.
	Port int
}

// Parse parses a location string, returning a Fields instance representing
// the decomposition of the location. On return the Fields.DriverType field
// may not be set: further processing may be required.
func Parse(loc string) (*Fields, error) {
	fields := &Fields{Loc: loc}

	if !strings.Contains(loc, "://") {
		if strings.Contains(loc, ":/") {
			// malformed location, such as "sqlite3:/path/to/file"
			return nil, errz.New(`parse location: invalid scheme: missing "://"`)
		}

		// no scheme: it's just a regular file path for a document such as an Excel file
		name := filepath.Base(loc)
		fields.Ext = filepath.Ext(name)
		if fields.Ext != "" {
			name = name[:len(name)-len(fields.Ext)]
		}

		fields.Name = name
		return fields, nil
	}

	if hasHTTPScheme(loc) {
		return parseHTTP(loc, fields)
	}

	// sqlite3 and duckdb are special cases: they are file-based DBs and their
	// URIs don't follow the network-URL pattern used by postgres/mysql/etc.
	const (
		sqlitePrefix = "sqlite3://"
		duckdbPrefix = "duckdb://"
	)
	if after, ok := strings.CutPrefix(loc, sqlitePrefix); ok {
		fpath := after

		fields.Scheme = "sqlite3"
		fields.DriverType = drivertype.SQLite
		fields.DSN = fpath

		// fpath could include params, e.g. "sqlite3://C:\sakila.db?param=val"
		if i := strings.IndexRune(fpath, '?'); i >= 0 {
			// Snip off the params
			fpath = fpath[:i]
		}

		name := filepath.Base(fpath)
		fields.Ext = filepath.Ext(name)
		if fields.Ext != "" {
			name = name[:len(name)-len(fields.Ext)]
		}

		fields.Name = name
		return fields, nil
	}

	// rqlite is a network SQL driver, but xo/dburl doesn't know its
	// scheme, so we parse it here rather than fall through to
	// dburl.Parse below.
	if strings.HasPrefix(loc, "rqlite://") {
		return parseRqlite(loc, fields)
	}

	// Likewise, xo/dburl doesn't know the databricks scheme.
	if strings.HasPrefix(loc, "databricks://") {
		return parseDatabricks(loc, fields)
	}

	// dburl knows the bigquery scheme, but can't parse a domain-scoped
	// project, whose colon isn't a port.
	if strings.HasPrefix(loc, bigQueryPrefix) {
		return parseBigQuery(loc, fields)
	}

	if after, ok := strings.CutPrefix(loc, duckdbPrefix); ok {
		fpath := after

		fields.Scheme = "duckdb"
		fields.DriverType = drivertype.DuckDB
		fields.DSN = fpath

		// fpath could include params, e.g. "duckdb://C:\sakila.duckdb?param=val"
		if i := strings.IndexRune(fpath, '?'); i >= 0 {
			// Snip off the params
			fpath = fpath[:i]
		}

		name := filepath.Base(fpath)
		fields.Ext = filepath.Ext(name)
		if fields.Ext != "" {
			name = name[:len(name)-len(fields.Ext)]
		}

		fields.Name = name
		return fields, nil
	}

	u, err := dburl.Parse(loc)
	if err != nil {
		return nil, parseError(loc, err)
	}

	fields.Scheme = u.OriginalScheme
	fields.DSN = u.DSN
	fields.User = u.User.Username()
	fields.Pass, _ = u.User.Password()
	fields.Hostname = u.Hostname()
	if u.Port() != "" {
		fields.Port, err = strconv.Atoi(u.Port())
		if err != nil {
			return nil, portError(loc)
		}
	}

	switch fields.Scheme {
	default:
		// dburl knows u.Scheme, which excludes any "+transport", so it's safe to
		// show.
		return nil, errz.Errorf("parse location: invalid scheme: %s", u.Scheme)
	case "sqlserver":
		fields.DriverType = drivertype.MSSQL

		u2, err := url.ParseRequestURI(loc)
		if err != nil {
			return nil, parseError(loc, err)
		}

		vals, err := url.ParseQuery(u2.RawQuery)
		if err != nil {
			return nil, parseError(loc, err)
		}
		fields.Name = vals.Get("database")
	case "postgres":
		fields.DriverType = drivertype.Pg
		fields.Name = strings.TrimPrefix(u.Path, "/")
	case "mysql":
		fields.DriverType = drivertype.MySQL
		fields.Name = strings.TrimPrefix(u.Path, "/")
	case "clickhouse":
		fields.DriverType = drivertype.ClickHouse
		fields.Name = strings.TrimPrefix(u.Path, "/")
		if fields.Name == "" {
			// ClickHouse also supports specifying the database via the
			// ?database= query parameter (e.g.
			// "clickhouse://localhost:9000?database=mydb").
			u2, err := url.ParseRequestURI(loc)
			if err == nil {
				fields.Name = u2.Query().Get("database")
			}
		}
	case "cassandra":
		fields.DriverType = drivertype.Cassandra
		fields.Name = strings.TrimPrefix(u.Path, "/")
	case "oracle":
		fields.DriverType = drivertype.Oracle
		fields.Name = strings.TrimPrefix(u.Path, "/")
	}

	return fields, nil
}

// parseError returns the error for a loc that Parse can't parse because of
// err. It shows the reason, but no part of loc other than a scheme that sq
// knows.
//
// Masking only the password isn't possible, because a malformed loc has no
// reliable place to look for it. A password with an unescaped '/', '?' or '#'
// in it, or with no '@' after it, can end up in the host, port, path, query or
// fragment.
func parseError(loc string, err error) error {
	return errz.Wrapf(httpz.URLErrorReason(err), "parse location: %s", maskMalformed(loc))
}

// portError is parseError for a port that's a number, but is too big. The
// conversion error isn't used, because it quotes the port.
func portError(loc string) error {
	return errz.Wrapf(strconv.ErrRange, "parse location: %s: invalid port", maskMalformed(loc))
}

// maskMalformed masks all of loc, except for a scheme that sq knows.
func maskMalformed(loc string) string {
	if scheme := Scheme(loc); scheme != "" {
		return scheme + "://xxxxx"
	}
	return "xxxxx"
}

// parseHTTP extracts the fields of a remote file URL without quoting
// credentials from the URL or its parse errors.
func parseHTTP(loc string, fields *Fields) (*Fields, error) {
	u, err := url.Parse(loc)
	if err != nil {
		return nil, errz.Wrap(httpz.RedactURLError(err), "parse location: invalid HTTP URL")
	}
	if u.Host == "" {
		return nil, errz.New("parse location: HTTP URL has no host")
	}
	fields.Scheme = u.Scheme
	fields.Hostname = u.Hostname()
	if port := u.Port(); port != "" {
		portNumber, err := strconv.ParseUint(port, 10, 16)
		if err != nil {
			// url.Parse already checked the syntax. The value is out of
			// range, and the conversion error quotes it.
			return nil, errz.Wrap(strconv.ErrRange, "parse location: invalid HTTP port")
		}
		fields.Port = int(portNumber)
	}

	name := path.Base(u.Path)
	fields.Ext = path.Ext(name)
	fields.Name = strings.TrimSuffix(name, fields.Ext)
	return fields, nil
}

// parseRqlite parses an rqlite:// location into fields. xo/dburl doesn't
// recognize the rqlite scheme, so this bypass uses url.ParseRequestURI
// directly. fields is partially populated by the caller; this function
// fills in the rqlite-specific bits.
func parseRqlite(loc string, fields *Fields) (*Fields, error) {
	u, err := url.ParseRequestURI(loc)
	if err != nil {
		return nil, parseError(loc, err)
	}

	fields.Scheme = u.Scheme
	fields.DriverType = drivertype.Rqlite
	fields.DSN = loc
	fields.Hostname = u.Hostname()
	if u.User != nil {
		fields.User = u.User.Username()
		fields.Pass, _ = u.User.Password()
	}
	if u.Port() != "" {
		fields.Port, err = strconv.Atoi(u.Port())
		if err != nil {
			return nil, portError(loc)
		}
	}
	fields.Name = strings.TrimPrefix(u.Path, "/")
	return fields, nil
}

// parseDatabricks parses a databricks:// location into fields. Like rqlite,
// xo/dburl doesn't recognize the scheme. The location's "catalog" query
// param, if any, is the source's Name.
func parseDatabricks(loc string, fields *Fields) (*Fields, error) {
	if _, err := parseRqlite(loc, fields); err != nil {
		return nil, err
	}

	u, err := url.ParseRequestURI(loc)
	if err != nil {
		return nil, parseError(loc, err)
	}

	fields.DriverType = drivertype.Databricks
	fields.Name = dbxQuery(u.RawQuery)["catalog"]
	return fields, nil
}

// Abs returns the absolute path of loc. That is, relative
// paths etc. are resolved. If loc is not a file path or
// it cannot be processed, loc is returned unmodified.
//
// Abs treats loc as placeholder-template bytes (the form in which
// source locations are stored): the cwd bytes joined in when
// absolutizing a relative path are literal filesystem bytes, so any
// '$' they contain is escaped via secret.Escape, while loc's typed
// bytes pass through exactly as typed. See absTemplatePath.
func Abs(loc string) string {
	if fpath, ok := isFpath(loc); ok {
		return fpath
	}

	return loc
}

// isFpath returns the absolute filepath and true if loc is a file
// path. The returned fpath is template bytes: cwd-derived bytes are
// escaped per absTemplatePath.
func isFpath(loc string) (fpath string, ok bool) {
	// This is not exactly an industrial-strength algorithm...

	// Excludes well-formed ${scheme:path} placeholders (e.g.
	// ${env:DSN}, ${keyring:abc}) — those resolve at use time and
	// must not be filepath-ified. Excludes malformed placeholder
	// syntax (refsErr != nil) too: a file literally named with
	// unclosed "${" would otherwise be opened as a path here, and
	// then fail much later with an opaque OS-level error. Bailing
	// here lets downstream surface a proper placeholder-parse
	// error. Files containing an escaped "$${...}" parse cleanly
	// (no refs) and are still treated as paths.
	if refs, refsErr := secret.ExtractRefs(loc); refsErr != nil || len(refs) > 0 {
		return "", false
	}

	// Inspect the leading "scheme:" token (the bytes before the first
	// colon), anchoring the URL/DSN checks on that token rather than
	// substring-matching anywhere in loc.
	if scheme, rest, found := strings.Cut(loc, ":"); found {
		if strings.HasPrefix(rest, "//") {
			// A "scheme://" authority form is a URL (a SQL driver DSN,
			// http/https, or an unknown/unsupported scheme), never a local
			// file path. Excluding unknown schemes here too avoids mangling
			// a mistyped URL into a garbage path before it fails downstream.
			return "", false
		}

		if isFileDBScheme(scheme) {
			// A leading "scheme:" token naming a file-based DB driver is a
			// bare DSN, not a path: "sqlite3:f.db", "duckdb:f.db", the
			// legacy "sqlite:f.db" spelling, and malformed single-slash
			// forms like "sqlite3:/path". A single-letter Windows volume
			// ("C:\db") is not such a scheme, so it stays a path,
			// dissolving the gh #797 trap without a dedicated drive-letter
			// branch. A colon inside a filename ("./dump.sqlite3:old.db"),
			// or a leading token that only looks like a network scheme
			// ("postgres:notes.csv"), likewise stays a path (gh #859).
			return "", false
		}
	}

	fpath, err := absTemplatePath(loc)
	if err != nil {
		return "", false
	}

	return fpath, true
}

// Type is an enumeration of the various types of source location.
type Type string

const (
	TypeStdin   = "stdin"
	TypeFile    = "local_file"
	TypeSQL     = "sql"
	TypeHTTP    = "http_file"
	TypeUnknown = "unknown"
)

// TypeOf returns the type of loc, or locTypeUnknown if it
// can't be determined.
func TypeOf(loc string) Type {
	switch {
	case loc == "@stdin":
		// Convention: the "location" of stdin is always "@stdin"
		return TypeStdin
	case IsSQL(loc):
		return TypeSQL
	case hasHTTPScheme(loc):
		return TypeHTTP
	default:
	}

	if _, err := filepath.Abs(loc); err != nil {
		return TypeUnknown
	}
	return TypeFile
}

// IsURL returns true if t is TypeHTTP or TypeSQL.
func (t Type) IsURL() bool {
	return t == TypeHTTP || t == TypeSQL
}

func hasHTTPScheme(loc string) bool {
	scheme, _, ok := strings.Cut(loc, "://")
	return ok && (strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https"))
}

// isHTTP tests if s is a well-structured HTTP or HTTPS url, and
// if so, returns the url and true.
func isHTTP(s string) (u *url.URL, ok bool) {
	var err error
	u, err = url.Parse(s)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, false
	}

	return u, true
}

// Redact returns a redacted version of the source location loc, with
// the password component (if any) masked, and the values of
// secret-bearing query parameters masked with the same "xxxxx"
// convention. HTTP URLs also mask the username, which can be a token, and
// signing credentials and API keys beyond the fields recognized by
// IsSecretQueryParam. A URL with ambiguous userinfo (see
// HasAmbiguousUserinfo) is masked in full. Otherwise non-secret bytes,
// including query parameter order and escaping, are preserved. Redact
// does not access the filesystem.
//
// Redact differs from StripSecrets, which removes secrets entirely so
// the location remains valid for reuse (e.g. as a shell-completion
// candidate); Redact output is for display and logging only.
//
// If loc contains one or more ${scheme:path} secret-resolver placeholders,
// each placeholder is temporarily replaced with a digit-only sentinel
// before standard URL/DSN redaction runs, then restored afterward.
// Placeholders survive redaction in every URL position (host, port,
// path, query) because the digit sentinel is valid in each. A
// placeholder in the password position is masked along with the
// password; the placeholder text is lost in the redacted form (use
// 'sq config keyring ls' to enumerate references). A secret query
// value composed entirely of placeholders likewise passes through
// verbatim; a mixed literal/placeholder value is masked like any
// literal secret.
func Redact(loc string) string {
	return RedactForDriver(loc, drivertype.None, false)
}

// RedactLiteral is like Redact, but for a location that holds literal
// text rather than a placeholder template, such as a location whose
// placeholders have already been resolved. Text shaped like a
// ${scheme:path} placeholder is treated as literal text, so credentials
// in it are masked like any others.
func RedactLiteral(loc string) string {
	return RedactForDriver(loc, drivertype.None, true)
}

// RedactForDriver is like Redact, but interprets connection string syntax
// using typ. Use drivertype.None if the driver is unknown. Set literal
// for a location whose placeholders have already been resolved.
func RedactForDriver(loc string, typ drivertype.Type, literal bool) string {
	if literal {
		return redactRawForDriver(loc, typ, nil)
	}
	return withPlaceholdersPreserved(loc, func(s string, sentinels []string) string {
		// A placeholder can supply the URL while the template adds
		// literal query or fragment parameters.
		if base, sep := splitDisplayQuery(s, sentinels); sep != "" && isOnlySentinels(base, sentinels) {
			return maskSecretQueryParams(s, sentinels)
		}
		if head, _, hasFrag := strings.Cut(s, "#"); hasFrag && isOnlySentinels(head, sentinels) {
			return maskSecretQueryParams(s, sentinels)
		}
		return redactRawForDriver(s, typ, sentinels)
	})
}

// RedactForDiagnostics returns a location suitable for errors and logs.
// An HTTP URL retains at most its scheme, host and port because its path
// and query can carry credentials. Other locations use Redact or
// RedactLiteral according to whether loc holds literal bytes.
func RedactForDiagnostics(loc string, literal bool) string {
	return RedactForDiagnosticsForDriver(loc, drivertype.None, literal)
}

// RedactForDiagnosticsForDriver is like RedactForDiagnostics, but interprets
// connection string syntax using typ.
func RedactForDiagnosticsForDriver(loc string, typ drivertype.Type, literal bool) string {
	if hasHTTPScheme(loc) {
		return httpz.RedactURLString(loc)
	}
	return RedactForDriver(loc, typ, literal)
}

// withPlaceholdersPreserved applies fn to loc with each ${scheme:path}
// placeholder swapped for a digit-only sentinel (see swapSentinels), then
// swaps the sentinels that survive fn back to their text. A sentinel that
// fn drops (for example because it sat in the password position) is not
// restored, so its placeholder text is dropped too. fn receives the
// sentinels that stand for a placeholder alone, which may be none.
//
// If loc has no parseable placeholders, no non-colliding sentinels can be
// found, or restoring fails (see sentinelSwap.restore), fn runs on loc
// unchanged with nil sentinels. For the callers here that is safe: placeholders are then
// treated like any literal text, and no credential leaks.
func withPlaceholdersPreserved(loc string, fn func(s string, sentinels []string) string) string {
	if !strings.Contains(loc, "${") {
		return fn(loc, nil)
	}
	sw, ok := swapSentinels(loc, true)
	if !ok {
		return fn(loc, nil)
	}
	out, ok := sw.restore(fn(sw.swapped, sw.pure))
	if !ok {
		return fn(loc, nil)
	}
	return out
}

// percentEscape matches one valid URL percent-escape.
var percentEscape = regexp.MustCompile(`%[[:xdigit:]]{2}`)

// maxSaltAttempts bounds the salt search of pickSentinelsFrom and
// swapSentinels.
const maxSaltAttempts = 1000

// sentinelSwap is a location with its placeholders swapped for sentinels.
// See swapSentinels.
type sentinelSwap struct {
	// swapped is the location with each placeholder swapped for its
	// sentinel.
	swapped string

	// sentinels holds each placeholder's sentinel, in order.
	sentinels []string

	// texts holds the text each sentinel replaced: the placeholder, and any
	// partial percent-escape before it.
	texts []string

	// pure holds the sentinels that replaced a placeholder alone, which
	// formatting treats as placeholders (see isOnlySentinels). A sentinel
	// that also replaced a partial escape is literal text to formatting, so
	// a secret holding it is masked or dropped like a mixed literal and
	// placeholder secret.
	pure []string
}

// restore returns s, formatted from sw.swapped, with each sentinel's match
// swapped back for its text. A sentinel that formatting dropped stays
// dropped. It returns ok=false if a sentinel occurs more than once in s, or
// the matches of two sentinels overlap. Formatting that decodes and then
// re-escapes can form a false copy of a sentinel from literal digits and the
// start of another sentinel, as when "%C3%A9%39%39%390000000000" before a
// sentinel becomes "%C3%A99990000000000".
func (sw sentinelSwap) restore(s string) (restored string, ok bool) {
	type match struct{ start, end, i int }
	matches := make([]match, 0, len(sw.sentinels))
	for i, sen := range sw.sentinels {
		j := strings.Index(s, sen)
		if j < 0 {
			continue
		}
		if strings.Contains(s[j+1:], sen) {
			return "", false
		}
		matches = append(matches, match{start: j, end: j + len(sen), i: i})
	}
	slices.SortFunc(matches, func(a, b match) int { return cmp.Compare(a.start, b.start) })

	var sb strings.Builder
	pos := 0
	for _, m := range matches {
		if m.start < pos {
			return "", false
		}
		sb.WriteString(s[pos:m.start])
		sb.WriteString(sw.texts[m.i])
		pos = m.end
	}
	sb.WriteString(s[pos:])
	return sb.String(), true
}

// swapSentinels swaps each of loc's ${scheme:path} placeholders for a
// digit-only sentinel (see pickSentinelsFrom), at the placeholder's parsed
// position, so a $$-escaped copy of a placeholder (literal text) is left
// alone. To restore after formatting, use sentinelSwap.restore. Set
// percentEscapes if a "%" in loc starts a URL percent-escape, as in a URL,
// and not if it's literal, as in a JDBC URL's property values.
//
// If percentEscapes is set, a placeholder after a partial percent-escape, as
// in "%4${env:X}", supplies the rest of that escape, so the location's
// escapes can't be decoded until the secret is known. The sentinel then
// replaces the partial escape too, since otherwise the escape would take the
// sentinel's first digits, and decoding, as of "%49" to "I", would destroy
// it.
//
// pickSentinelsFrom checks each candidate against loc alone, which misses a
// sentinel formed by literal digits next to another sentinel, as in
// "99990000000000${env:DB}". Restoring that would put the wrong placeholder
// in place of the digits. So swapSentinels accepts sentinels only if, for
// each, counting overlapping matches:
//
//   - Its tail, the sentinel less its first two digits, occurs exactly once in
//     the result. The tail allows for formatting that escapes the byte before
//     a sentinel, as when "é" becomes "%C3%A9", supplying a leading digit.
//   - If percentEscapes is set, the whole sentinel occurs exactly once in the
//     URL-decoded result, so decoding, as of "%39", can't form another copy,
//     or take a sentinel's first digits. Otherwise it occurs at most once,
//     since a literal "%2" before a sentinel decodes to take its first digit.
//
// It returns ok=false if loc has no placeholders, a placeholder is
// malformed, or the salt search fails.
func swapSentinels(loc string, percentEscapes bool) (sw sentinelSwap, ok bool) {
	spans, err := secret.RefSpans(loc)
	if err != nil || len(spans) == 0 {
		return sentinelSwap{}, false
	}
	sw.texts = make([]string, len(spans))
	isPure := make([]bool, len(spans))
	prevEnd := 0
	for i, span := range spans {
		if percentEscapes {
			spans[i][0] = prevEnd + partialEscapeStart(loc[prevEnd:span[0]])
		}
		sw.texts[i] = loc[spans[i][0]:span[1]]
		isPure[i] = spans[i][0] == span[0]
		prevEnd = span[1]
	}

	decodedOK := occursAtMostOnce
	if percentEscapes {
		decodedOK = occursOnce
	}
	for salt := 0; salt < maxSaltAttempts; salt++ {
		if sw.sentinels, salt, ok = pickSentinelsFrom(loc, len(spans), salt); !ok {
			return sentinelSwap{}, false
		}
		var sb strings.Builder
		pos := 0
		for i, span := range spans {
			sb.WriteString(loc[pos:span[0]])
			sb.WriteString(sw.sentinels[i])
			pos = span[1]
		}
		sb.WriteString(loc[pos:])
		sw.swapped = sb.String()

		decoded := decodeEscapes(sw.swapped)
		if !slices.ContainsFunc(sw.sentinels, func(sen string) bool {
			return !occursOnce(sw.swapped, sen[2:]) || !decodedOK(decoded, sen)
		}) {
			for i, sen := range sw.sentinels {
				if isPure[i] {
					sw.pure = append(sw.pure, sen)
				}
			}
			return sw, true
		}
	}
	return sentinelSwap{}, false
}

// partialEscapeStart returns the start of the run of partial percent-escapes
// that ends s, or len(s) if s doesn't end with one. A partial escape is a "%"
// alone or with one hex digit, that no earlier escape in s includes. Taking
// the whole run, as in "%%4", leaves no "%" before the run to form an escape
// with what follows it.
func partialEscapeStart(s string) int {
	// partial[i] reports whether a partial escape starts at s[i].
	partial := make([]bool, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			continue
		}
		if i+2 < len(s) && isHexDigit(s[i+1]) && isHexDigit(s[i+2]) {
			i += 2
			continue
		}
		partial[i] = true
	}

	end := len(s)
	for {
		switch {
		case end >= 1 && partial[end-1]:
			end--
		case end >= 2 && partial[end-2] && isHexDigit(s[end-1]):
			end -= 2
		default:
			return end
		}
	}
}

// isHexDigit reports whether c is a hexadecimal digit.
func isHexDigit(c byte) bool {
	return ('0' <= c && c <= '9') || ('a' <= c && c <= 'f') || ('A' <= c && c <= 'F')
}

// occursOnce reports whether sub occurs in s exactly once, counting
// overlapping matches.
func occursOnce(s, sub string) bool {
	i := strings.Index(s, sub)
	return i >= 0 && !strings.Contains(s[i+1:], sub)
}

// occursAtMostOnce reports whether sub occurs in s at most once, counting
// overlapping matches.
func occursAtMostOnce(s, sub string) bool {
	i := strings.Index(s, sub)
	return i < 0 || !strings.Contains(s[i+1:], sub)
}

// decodeEscapes returns s with its URL escapes decoded. If s has a malformed
// escape, which can coexist with valid escapes in another field, each valid
// escape is decoded.
func decodeEscapes(s string) string {
	decoded, err := url.PathUnescape(s)
	if err != nil {
		decoded = percentEscape.ReplaceAllStringFunc(s, func(e string) string {
			unescaped, _ := url.PathUnescape(e)
			return unescaped
		})
	}
	return decoded
}

// pickSentinelsFrom chooses n digit-only sentinel strings, valid in every
// URL position including the port, starting the salt search at salt start.
// It rejects a candidate if its suffix after the first two digits occurs in
// the raw or URL-decoded input. Escaping can supply those first digits, as
// when ")" becomes "%29". It returns the sentinels and their salt. To swap
// the sentinels into loc, use swapSentinels, which also checks the result.
//
// The search bumps the salt when a candidate collides and returns
// ok=false once it reaches maxSaltAttempts.
func pickSentinelsFrom(loc string, n, start int) (sentinels []string, salt int, ok bool) {
	decoded := decodeEscapes(loc)
	for salt = start; salt < maxSaltAttempts; salt++ {
		candidates := make([]string, n)
		clash := false
		for i := range candidates {
			candidate := fmt.Sprintf("9999%03d%07d9999", salt, i)
			tail := candidate[2:]
			if strings.Contains(loc, tail) || strings.Contains(decoded, tail) {
				clash = true
				break
			}
			candidates[i] = candidate
		}
		if !clash {
			return candidates, salt, true
		}
	}
	return nil, salt, false
}

// redactRawForDriver is the underlying URL/DSN redactor. It masks the
// userinfo password, keyword connection string secrets, and the values of
// secret-bearing query parameters. When RedactForDriver has swapped the
// location's ${scheme:path} placeholders for sentinels, it passes them here
// so that a secret value composed entirely of sentinels is recognized as a
// placeholder template, not a literal secret, and left intact. sentinels is
// nil when loc has no placeholders to preserve, and on Redact's fallback
// path where placeholders remain in loc and are masked like any literal
// secret.
func redactRawForDriver(loc string, typ drivertype.Type, sentinels []string) string {
	if loc == "" {
		return loc
	}
	scheme, rest, hasColon := strings.Cut(loc, ":")
	fileDB := hasColon && isFileDBScheme(scheme)
	bareFileDB := fileDB && !strings.HasPrefix(rest, "//")
	// An absolute or dot-relative path after a file DB scheme is opaque.
	// Otherwise the scheme can also be a native MySQL username.
	if bareFileDB && (strings.HasPrefix(rest, "/") || windowsDriveRoot.MatchString(rest) || hasDotRelativePrefix(rest)) {
		return maskSecretQueryParams(loc, sentinels)
	}
	if !hasURLScheme(loc) {
		if redacted, ok := redactDSN(loc, typ, sentinels); ok {
			return redacted
		}
	}
	if hasAmbiguousUserinfo(loc, sentinels) {
		return "xxxxx"
	}

	// url.Parse takes the colon of a domain-scoped BigQuery project to
	// precede a port. A valid location has no userinfo to mask.
	if strings.HasPrefix(loc, bigQueryPrefix) {
		if _, _, _, err := splitBigQuery(loc, sentinels); err == nil {
			return maskSecretQueryParams(loc, sentinels)
		}
	}

	var redacted string
	switch {
	case bareFileDB:
		// In a bare file DB location the filename is opaque.
		redacted = loc
	case strings.HasPrefix(loc, "/"), fileDB:
		// File-style locations have no userinfo, but a "user:password@"
		// in the path is masked: it is likely a DSN that was mistaken for
		// a relative file path and absolutized, such as
		// "/home/alice/token:<PAT>@host/...". They may also carry
		// secret-bearing query params (e.g. sqlite3's "?_auth_pass=..."),
		// masked below.
		redacted = maskSpans(loc, redactRawUserinfoSpans(loc))
	case strings.HasPrefix(loc, "http://"), strings.HasPrefix(loc, "https://"),
		strings.HasPrefix(loc, "rqlite://"), strings.HasPrefix(loc, "databricks://"):
		u, err := url.ParseRequestURI(loc)
		if err != nil {
			redacted = redactBestEffortDisplay(loc, sentinels)
			break
		}
		redacted = u.Redacted()
		// ParseRequestURI reads a '#' in the path as path text, which
		// Redacted escapes. Keep it as '#' so that the fragment is scanned
		// below. A parsed userinfo can't contain '#', so the part before it
		// holds any password.
		if head, frag, ok := strings.Cut(loc, "#"); ok {
			if u, err = url.ParseRequestURI(head); err == nil {
				redacted = u.Redacted() + "#" + frag
			}
		}
	case IsSQL(loc), strings.HasPrefix(rest, "//") && isDBURLDatabaseScheme(scheme):
		// Redaction only needs the URL text. dburl.Parse can inspect a
		// filesystem path while resolving the scheme or building a DSN.
		u, err := url.Parse(loc)
		if err != nil {
			redacted = redactBestEffortDisplay(loc, sentinels)
			break
		}
		redacted = u.Redacted()
	default:
		redacted = redactBestEffortDisplay(loc, sentinels)
	}

	// Check loc itself for a scheme: Redacted turns "db://?x" into "db:?x".
	spans := secretQueryAndFragmentSpans(redacted, sentinels, hasURLScheme(loc))
	return maskSpans(redacted, append(spans, httpUsernameSpans(redacted, sentinels)...))
}

// httpUserinfo returns the offsets of the userinfo in an HTTP URL: the start
// and end of the username, and the '@' that ends the userinfo. An unescaped
// '#' before the '@' counts as part of the userinfo.
func httpUserinfo(loc string) (start, end, at int, ok bool) {
	if !hasHTTPScheme(loc) {
		return 0, 0, 0, false
	}
	start = strings.Index(loc, "://") + len("://")
	authority := loc[start:]
	if i := strings.IndexAny(authority, "/?"); i >= 0 {
		authority = authority[:i]
	}
	i := strings.LastIndexByte(authority, '@')
	if i < 0 {
		return 0, 0, 0, false
	}
	username, _, _ := strings.Cut(authority[:i], ":")
	return start, start + len(username), start + i, true
}

// httpUsernameSpans returns the span of the username in an HTTP URL, unless
// it's empty or made up entirely of sentinels. Servers such as GitHub accept
// an access token as the username.
func httpUsernameSpans(loc string, sentinels []string) [][2]int {
	start, end, _, ok := httpUserinfo(loc)
	if !ok || start == end || isOnlySentinels(loc[start:end], sentinels) {
		return nil
	}
	return [][2]int{{start, end}}
}

// isDBURLDatabaseScheme looks up registered schemes and aliases without
// parsing the URL or resolving file paths.
func isDBURLDatabaseScheme(scheme string) bool {
	base, _, _ := strings.Cut(strings.ToLower(scheme), "+")
	driver, _ := dburl.SchemeDriverAndAliases(base)
	return driver != "" && driver != "file"
}

// splitDisplayQuery preserves the original separator. A placeholder can
// supply a URL that already includes the first query parameter.
func splitDisplayQuery(loc string, sentinels []string) (base, sep string) {
	if len(sentinels) > 0 && strings.HasPrefix(loc, sentinels[0]+"&") {
		return sentinels[0], "&"
	}
	if base, _, ok := strings.Cut(loc, "?"); ok {
		return base, "?"
	}
	return loc, ""
}

// maskSecretQueryParams masks the value of each secret-bearing
// parameter in the query and fragment of loc (per isSecretURLParam)
// with "xxxxx", preserving non-secret bytes verbatim. An unencoded '#'
// does not end a secret value, and text after '#' is scanned for
// credential keys as untrusted input.
func maskSecretQueryParams(loc string, sentinels []string) string {
	return maskSpans(loc, secretQueryAndFragmentSpans(loc, sentinels, hasURLScheme(loc)))
}

// redactRawURLUserinfo masks the password in the userinfo of a
// "scheme://" URL, read the way url.Parse reads it: the userinfo runs
// from "://" to the last '@' before the next '/', '?' or '#', and the
// username ends at its first ':'. So a password with an unescaped ':'
// or '@' in it ("alice:p:ss@w@db") is masked whole. Neither class
// excludes whitespace: a userinfo with a space in it is malformed, which
// is exactly when this fallback runs, and its password must still be
// masked.
var redactRawURLUserinfo = regexp.MustCompile(`(://)([^:/?#]*):[^/?#]+@`)

// redactRawUserinfo masks the password portion of any other
// "user:pw@host" pattern, whether preceded by a query separator, or
// appearing at the very start of the input. Captures the leading anchor
// (start-of-string or one of : / @) and the username separately so the
// replacement preserves them both. The username group is optional
// ("*"), so a password-only userinfo (":pw@host") is masked too. The
// password character class excludes ':' so that the match can't start
// at an earlier colon, such as the one in a "${file:...}" placeholder,
// and excludes "/" so a greedy match can't swallow a "://" scheme prefix
// when anchored at "^".
var redactRawUserinfo = regexp.MustCompile(`(^|[:/@])([^:/?@]*):[^:/?#]+@`)

// mysqlDSNTransport matches native MySQL's default transport and TCP or
// Unix transports, including those that use the default address.
var mysqlDSNTransport = regexp.MustCompile(`^(?:tcp|unix|(?:tcp[46]?|unix)\(.*\))?$`)

// windowsDriveRoot matches a Windows drive root on any host OS.
var windowsDriveRoot = regexp.MustCompile(`^[a-zA-Z]:[/\\]`)

// hasDotRelativePrefix recognizes explicit relative paths on any host OS.
func hasDotRelativePrefix(loc string) bool {
	return strings.HasPrefix(loc, "./") || strings.HasPrefix(loc, "../") ||
		strings.HasPrefix(loc, `.\`) || strings.HasPrefix(loc, `..\`)
}

func mysqlDSNSpans(loc string, colon, at, dbStart int, sentinels []string) [][2]int {
	spans := [][2]int{{colon + 1, at}}
	if base, query, ok := strings.Cut(loc[dbStart:], "?"); ok {
		spans = append(spans, urlSecretQueryValueSpans(query, dbStart+len(base)+1, sentinels, false, true)...)
	}
	return spans
}

// mysqlDSNBounds returns the password delimiters and database offset
// for a native MySQL DSN, including passwords containing slashes.
func mysqlDSNBounds(loc string) (colon, at, dbStart int, ok bool) {
	dbStart = strings.LastIndexByte(loc, '/') + 1
	if dbStart == 0 {
		return 0, 0, 0, false
	}
	addr := loc[:dbStart-1]
	at = strings.LastIndexByte(addr, '@')
	if at < 0 || !mysqlDSNTransport.MatchString(addr[at+1:]) {
		return 0, 0, 0, false
	}
	// The username itself may be an email address. Only the final
	// '@' before the transport separates userinfo from the address.
	user, password, ok := strings.Cut(addr[:at], ":")
	if !ok || password == "" || strings.ContainsAny(user, "/?#") {
		return 0, 0, 0, false
	}
	// A drive root can also be a one-letter username and a slash-leading
	// password. Without a file DB prefix, prefer the DSN interpretation
	// only with a nonempty transport address. Both tcp and tcp() use
	// the default address.
	if windowsDriveRoot.MatchString(loc) && (!strings.HasSuffix(addr, ")") || strings.HasSuffix(addr, "()")) {
		return 0, 0, 0, false
	}
	return len(user), at, dbStart, true
}

// redactRawDSNPwKey matches the "key=" prefix of "PWD=value" / "password=value"
// assignments for shortFileName's filename fallback, which must not mask
// non-password tokens such as "report;token=summary.csv".
var redactRawDSNPwKey = regexp.MustCompile(`(?i)\b(?:pwd|password|passwd|pw)\s*=`)

// redactRawURLPathDSNPw is redactRawDSNPw for the part of a URL before
// its query. The value also stops at '/', '?', '#' and '@', so a match
// inside the userinfo or path, as in "alice:pw=abc@db/sakila", can't
// run on into the host, path, query or fragment.
var redactRawURLPathDSNPw = regexp.MustCompile(`(?i)(\b(?:pwd|password|passwd|pw)\s*=)\s*[^;&\s/?#@]+`)

// urlSchemePattern matches a URL scheme (RFC 3986 section 3.1), or empty.
var urlSchemePattern = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9+.-]*)?$`)

// hasURLScheme reports whether loc starts with a URL scheme, possibly
// empty, followed by "://". A "://" later in loc, as in the ODBC-style
// "Server=host;Password=pw;Url=http://x", doesn't count.
func hasURLScheme(loc string) bool {
	scheme, _, ok := strings.Cut(loc, "://")
	return ok && urlSchemePattern.MatchString(scheme)
}

// redactRawSecretKey matches a secret-candidate "key=" assignment at the
// start of input or after whitespace, stopping at '=' so a value cannot
// hide the next pair.
var redactRawSecretKey = regexp.MustCompile(`(?:^|\s)([a-zA-Z_][a-zA-Z0-9_.-]*)\s*=`)

// redactBestEffortDisplay applies regex-based credential masking to
// inputs that the structured parsers (url.ParseRequestURI / dburl.Parse)
// could not handle, for display, as in Redact and Short. It catches the
// URL userinfo "user:pw@" pattern, the common DSN/ODBC "PWD=value" form,
// and the value of any query parameter that IsSecretQueryParam reports as
// secret, such as "?sslpassword=value". Other credential-bearing shapes
// will pass through unmasked, so don't use this in an error message: see
// parseError.
//
// If loc's ${scheme:path} placeholders have been swapped for sentinels
// (see withPlaceholdersPreserved), sentinels holds them, and a secret
// value made up entirely of sentinels is kept, so its placeholders
// survive.
//
// A URL (see hasURLScheme) is read by URL rules, the way Redact's own
// query masking reads it: the query is split into pairs on '&', each
// split at its first '='. So "?caption=a?token=b" has only the key
// "caption". An unencoded '#' does not terminate a secret query value,
// and any remaining text after '#' is scanned for credential keys as
// untrusted input while benign fragments such as "#top" stay intact.
// The DSN "PWD=value" pattern applies only before the query and
// fragment, where it can't stop at the end of a query value, and its
// value stops at '/', '?', '#' and '@'.
//
// Any other loc, such as an ODBC-style "Server=...;PWD=..." string,
// follows no URL rules, so all of it is scanned for secret "key=value"
// pairs, even if it contains a URL, as in "...;PWD=a/b;Url=http://x". The
// URL pattern for "PWD=value" would stop at the '/' in "a/b".
func redactBestEffortDisplay(loc string, sentinels []string) string {
	spans := redactRawUserinfoSpans(loc)
	if !hasURLScheme(loc) {
		pathEnd := strings.IndexAny(loc, "?#")
		if pathEnd < 0 {
			pathEnd = len(loc)
		}
		base := loc[:pathEnd]
		assignmentStart := 0
		// Dot-prefixed paths can contain connection string delimiters.
		// Otherwise require a separator before the first assignment
		// and no DSN delimiters. In either case scan the query suffix.
		sep := strings.IndexAny(base, `/\`)
		if hasDotRelativePrefix(base) ||
			(sep > 0 && strings.IndexByte(base, '=') > sep && !strings.ContainsAny(base, ":;&")) {
			assignmentStart = pathEnd
		}
		spans = append(spans, redactKeywordValueSpans(loc[assignmentStart:], assignmentStart, sentinels)...)
		return maskSpans(loc, spans)
	}

	spans = append(spans, httpUsernameSpans(loc, sentinels)...)
	return maskSpans(loc, append(spans, urlDisplaySpans(loc, sentinels)...))
}

// urlDisplaySpans finds password assignments in the URL path and secret
// query or fragment values. The same rules apply to URLs embedded in a
// DSN field.
func urlDisplaySpans(loc string, sentinels []string) [][2]int {
	var spans [][2]int
	beforeSuffix := loc
	if i := strings.IndexAny(loc, "?#"); i >= 0 {
		beforeSuffix = loc[:i]
	}
	for _, m := range redactRawURLPathDSNPw.FindAllStringSubmatchIndex(beforeSuffix, -1) {
		if !isOnlySentinels(strings.TrimSpace(beforeSuffix[m[3]:m[1]]), sentinels) {
			spans = append(spans, [2]int{m[3], m[1]})
		}
	}
	return append(spans, secretQueryAndFragmentSpans(loc, sentinels, hasURLScheme(loc))...)
}

// secretQueryAndFragmentSpans returns the value spans of secret-bearing
// parameters in the query and fragment of loc. A '#' inside a secret
// parameter value does not end the value, so a password such as
// "?password=ab#cd" is masked or stripped in full rather than leaking
// "#cd". Any remaining text after '#' is scanned as untrusted input for
// secret key=value pairs. The base decides whether the names of signed
// HTTP request credentials count as secret, on both sides of the '#'.
// Set isURL if loc is a URL and not a file path, in which the text after a
// '?' can be part of a file's name.
func secretQueryAndFragmentSpans(loc string, sentinels []string, isURL bool) [][2]int {
	head, _, hasFrag := strings.Cut(loc, "#")
	base, sep := splitDisplayQuery(head, sentinels)
	httpURL := isHTTPBase(base, sentinels)
	if sep != "" {
		start := len(base) + len(sep)
		bareParams := isURL || hasPlaceholderPrefix(base, sentinels)
		return urlSecretQueryValueSpans(loc[start:], start, sentinels, httpURL, bareParams)
	}
	if hasFrag {
		start := len(head) + 1
		return secretFragmentSpans(loc[start:], start, sentinels, httpURL)
	}
	return nil
}

// redactRawQueryKey matches the "key=" of a "key=value" pair after a
// '?', '&', ';' or '#' separator, capturing the key. It stops at the
// '=', so it never consumes a value, and a value with an embedded
// "?key=" can't hide the pair that follows it.
var redactRawQueryKey = regexp.MustCompile(`[?&;#]([^=?&;#]+)=`)

// redactKeywordValueSpans finds both secret parameters and keyword
// assignments in the original text so a mask cannot hide another match.
func redactKeywordValueSpans(s string, offset int, sentinels []string) [][2]int {
	spans := redactRawSecretQueryValueSpans(s, offset, sentinels)
	return append(spans, redactRawKeywordSecretSpans(s, offset, sentinels)...)
}

// urlSecretQueryValueSpans returns the value span of each secret pair in
// query, a URL query without its leading '?', read as
// replaceSecretQueryValues reads it: pairs split on '&', each split at
// its first '=', with surrounding spaces removed from the key before
// unescaping. A value is also secret if it has credentials of its own (see
// hasEmbeddedUserinfo). If bareParams is true, so is the whole of a param
// that has no '=', as in "?hunter2". Empty values and values made up entirely
// of sentinels are skipped. A '#' inside a secret value is included in the
// masked span; any text after '#' outside a secret value is scanned by
// secretFragmentSpans. The offset is the position of query in the
// string being masked.
func urlSecretQueryValueSpans(query string, offset int, sentinels []string, httpURL, bareParams bool) [][2]int {
	var spans [][2]int
	pos := 0
	for pos < len(query) {
		end := strings.IndexByte(query[pos:], '&')
		if end < 0 {
			end = len(query)
		} else {
			end += pos
		}
		pair := query[pos:end]
		k, v, ok := strings.Cut(pair, "=")
		if ok && !strings.Contains(k, "#") {
			if isSecretURLParam(unescapeQueryKey(k), httpURL) || hasEmbeddedUserinfo(v) {
				if v != "" && !isOnlySentinels(v, sentinels) {
					valStart := offset + pos + len(k) + 1
					spans = append(spans, [2]int{valStart, valStart + len(v)})
				}
				if strings.Contains(v, "#") && end < len(query) {
					return append(spans, secretFragmentSpans(query[end+1:], offset+end+1, sentinels, httpURL)...)
				}
				pos = end + 1
				continue
			}
		} else if param, _, _ := strings.Cut(pair, "#"); bareParams && param != "" && !isOnlySentinels(param, sentinels) {
			spans = append(spans, [2]int{offset + pos, offset + pos + len(param)})
		}
		if hashIdx := strings.IndexByte(pair, '#'); hashIdx >= 0 {
			fragStart := pos + hashIdx + 1
			return append(spans, secretFragmentSpans(query[fragStart:], offset+fragStart, sentinels, httpURL)...)
		}
		pos = end + 1
	}
	return spans
}

// userinfoUnescaper decodes only the delimiters of a URL's userinfo, so that
// it works on a value that url.QueryUnescape rejects.
var userinfoUnescaper = strings.NewReplacer("%3A", ":", "%3a", ":", "%40", "@")

// hasEmbeddedUserinfo reports whether v, the value of a query parameter, has a
// colon before an '@', escaped or not. That matches a URL that has a
// username or password, such as "http://bob:hunter2@proxy:3128", and
// "bob:hunter2@proxy". The colon of a Windows drive doesn't count.
func hasEmbeddedUserinfo(v string) bool {
	v = userinfoUnescaper.Replace(v)
	if windowsDriveRoot.MatchString(v) {
		v = v[2:]
	}
	at := strings.LastIndexByte(v, '@')
	return at >= 0 && strings.Contains(v[:at], ":")
}

// secretFragmentSpans returns the value spans of secret-bearing
// key=value pairs in a URL fragment (the text after '#'). A key can
// follow '&', ';', '?' or another '#', so a pair such as
// "#x#password=s3cret" is still found. As in a query, only '&' ends a
// secret value, so "#password=ab#cd;ef" is masked in full.
func secretFragmentSpans(frag string, offset int, sentinels []string, httpURL bool) [][2]int {
	var spans [][2]int
	pos := 0
	for pos < len(frag) {
		end := len(frag)
		if i := strings.IndexAny(frag[pos:], "&;?"); i >= 0 {
			end = pos + i
		}
		if i := secretFragmentValueStart(frag[pos:end], httpURL); i >= 0 {
			valStart := pos + i
			end = len(frag)
			if i = strings.IndexByte(frag[valStart:], '&'); i >= 0 {
				end = valStart + i
			}
			if v := frag[valStart:end]; v != "" && !isOnlySentinels(v, sentinels) {
				spans = append(spans, [2]int{offset + valStart, offset + end})
			}
		}
		pos = end + 1
	}
	return spans
}

// secretFragmentValueStart returns the index in tok at which the value
// of a secret key=value pair starts, or -1. The key starts at the
// beginning of tok, or after a '#' (or "%23", see nextFragmentHash).
func secretFragmentValueStart(tok string, httpURL bool) int {
	start := 0
	for {
		k, _, ok := strings.Cut(tok[start:], "=")
		if !ok {
			return -1
		}
		idx, width := nextFragmentHash(k)
		if idx < 0 {
			if isSecretURLParam(unescapeQueryKey(k), httpURL) {
				return start + len(k) + 1
			}
			if idx, width = nextFragmentHash(tok[start:]); idx < 0 {
				return -1
			}
		}
		start += idx + width
	}
}

// nextFragmentHash returns the byte index and width of the first '#' or
// "%23" in s, or (-1, 0) if neither is present. url.URL.Redacted escapes
// any '#' inside a fragment as "%23", so scanning fragments treats both
// as fragment-internal '#' delimiters.
func nextFragmentHash(s string) (idx, width int) {
	hashIdx := strings.IndexByte(s, '#')
	escIdx := strings.Index(s, "%23")
	if hashIdx >= 0 && (escIdx < 0 || hashIdx < escIdx) {
		return hashIdx, 1
	}
	if escIdx >= 0 {
		return escIdx, 3
	}
	return -1, 0
}

// The redactRaw*Spans functions each return the [start, end) byte
// ranges of loc that one pattern would mask, all found in the same
// original loc, and maskSpans masks their union. Finding them all
// before masking any means no pattern can hide text from another: when
// the patterns were applied one after another, masking a userinfo
// password could remove the "&key=" that marks a secret query value, as
// in "?/:&pw=@secret", and the DSN pattern could consume the "?key=" of
// one, as in "pw=?pw= secret".

// redactRawUserinfoSpans returns the password span of each
// redactRawURLUserinfo and redactRawUserinfo match in loc.
func redactRawUserinfoSpans(loc string) [][2]int {
	if !strings.Contains(loc, "@") || !strings.Contains(loc, ":") {
		return nil
	}
	var spans [][2]int
	for _, re := range []*regexp.Regexp{redactRawURLUserinfo, redactRawUserinfo} {
		for _, m := range re.FindAllStringSubmatchIndex(loc, -1) {
			// Group 2 is the username. The password runs from after
			// the ':' that follows it to before the final '@'.
			spans = append(spans, [2]int{m[5] + 1, m[1] - 1})
		}
	}
	return spans
}

// redactRawSecretQueryValueSpans returns the value span of each
// "key=value" pair in s whose key IsSecretQueryParam reports as secret,
// unless the value is empty or made up entirely of sentinels. A pair
// follows a '?', '&', ';' or '#', and its value runs to the next '&' or
// ';', or through the matching closing delimiter when wrapped in quotes
// or braces (to the end of s if unterminated). The key is trimmed and
// unescaped before the check, so "ssl%70assword" counts as "sslpassword".
// The spans are offset by offset, the position of s in the string being
// masked.
func redactRawSecretQueryValueSpans(s string, offset int, sentinels []string) [][2]int {
	var spans [][2]int
	valEnd := 0 // End of the last secret value found.
	for _, m := range redactRawQueryKey.FindAllStringSubmatchIndex(s, -1) {
		if m[0] < valEnd {
			// This "key=" is inside a secret value.
			continue
		}
		key := strings.TrimSpace(s[m[2]:m[3]])
		if unescaped, err := url.QueryUnescape(key); err == nil {
			key = unescaped
		}
		if !IsSecretQueryParam(key) {
			continue
		}
		valStart, end, wrapped := scanFallbackValue(s, m[1], "&;")
		if end == valStart {
			continue
		}
		content := s[valStart:end]
		if wrapped {
			content = s[valStart+1 : end-1]
		}
		if isOnlySentinels(content, sentinels) {
			continue
		}
		spans = append(spans, [2]int{offset + valStart, offset + end})
		valEnd = end
	}
	return spans
}

// redactRawKeywordSecretSpans returns the value span of each start- or
// whitespace-delimited "key=value" pair in s whose key IsSecretQueryParam
// reports as secret. Quoted and braced values are scanned with escape
// handling, failing closed to the end of s when unterminated.
func redactRawKeywordSecretSpans(s string, offset int, sentinels []string) [][2]int {
	var spans [][2]int
	valEnd := 0
	for _, m := range redactRawSecretKey.FindAllStringSubmatchIndex(s, -1) {
		if m[0] < valEnd {
			continue
		}
		if !IsSecretQueryParam(s[m[2]:m[3]]) {
			continue
		}
		valStart, end, wrapped := scanFallbackValue(s, m[1], ";& \t\n\r\v\f")
		if end == valStart {
			continue
		}
		content := s[valStart:end]
		if wrapped {
			content = s[valStart+1 : end-1]
		}
		if isOnlySentinels(content, sentinels) {
			continue
		}
		spans = append(spans, [2]int{offset + valStart, offset + end})
		valEnd = end
	}
	return spans
}

// scanFallbackValue locates the end of a secret value beginning at pos
// (immediately after '='). Values starting with '\”, '"' or '{' are
// scanned through their matching closing delimiter (honoring \', \\, ”,
// "", }} and literal ${scheme:path} placeholders); an unterminated
// delimiter fails closed by consuming through len(s). Unquoted values end
// at the first byte in stopChars (honoring backslash escapes when
// stopChars includes space).
func scanFallbackValue(s string, pos int, stopChars string) (start, end int, wrapped bool) {
	start = pos
	for start < len(s) && strings.IndexByte(pgSpace, s[start]) >= 0 {
		start++
	}
	if start >= len(s) {
		return start, start, false
	}
	switch s[start] {
	case '\'':
		end, wrapped = scanSingleQuotedValue(s, start)
		return start, end, wrapped
	case '"':
		end, wrapped = scanDoubleQuotedValue(s, start)
		return start, end, wrapped
	case '{':
		end, wrapped = scanBracedValue(s, start)
		return start, end, wrapped
	default:
		return start, scanUnquotedValue(s, start, stopChars), false
	}
}

func scanSingleQuotedValue(s string, start int) (end int, wrapped bool) {
	for i := start + 1; i < len(s); i++ {
		if s[i] == '\\' {
			if i+1 < len(s) {
				i++
			}
			continue
		}
		if s[i] == '\'' {
			if i+1 < len(s) && s[i+1] == '\'' {
				i++
				continue
			}
			return i + 1, true
		}
	}
	return len(s), false
}

func scanDoubleQuotedValue(s string, start int) (end int, wrapped bool) {
	for i := start + 1; i < len(s); i++ {
		if s[i] == '"' {
			if i+1 < len(s) && s[i+1] == '"' {
				i++
				continue
			}
			return i + 1, true
		}
	}
	return len(s), false
}

func scanBracedValue(s string, start int) (end int, wrapped bool) {
	nextClose := -1
	for i := start + 1; i < len(s); i++ {
		if s[i] == '$' && i+1 < len(s) && s[i+1] == '{' {
			if nextClose < i+2 {
				rel := strings.IndexByte(s[i+2:], '}')
				if rel < 0 {
					return len(s), false
				}
				nextClose = i + 2 + rel
			}
			if isLiteralPlaceholder(s[i : nextClose+1]) {
				i = nextClose
				continue
			}
		}
		if s[i] == '}' {
			if i+1 < len(s) && s[i+1] == '}' {
				i++
				continue
			}
			return i + 1, true
		}
	}
	return len(s), false
}

// isLiteralPlaceholder reports whether tok has the shape "${scheme:path}"
// with a lowercase alphanumeric scheme starting with an ASCII letter and a
// non-empty path containing no '}'.
func isLiteralPlaceholder(tok string) bool {
	if len(tok) < 6 || tok[0] != '$' || tok[1] != '{' || tok[len(tok)-1] != '}' {
		return false
	}
	body := tok[2 : len(tok)-1]
	if body[0] < 'a' || body[0] > 'z' {
		return false
	}
	for i := 1; i < len(body); i++ {
		c := body[i]
		if c == ':' {
			return i < len(body)-1
		}
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return false
}

func scanUnquotedValue(s string, start int, stopChars string) int {
	allowBackslashEscape := strings.IndexByte(stopChars, ' ') >= 0
	for i := start; i < len(s); i++ {
		if allowBackslashEscape && s[i] == '\\' {
			if i+1 < len(s) {
				i++
			}
			continue
		}
		if strings.IndexByte(stopChars, s[i]) >= 0 {
			return i
		}
	}
	return len(s)
}

// redactRawDSNPasswordSpans returns the value span of each password-key
// assignment matched by redactRawDSNPwKey in s using scanFallbackValue.
// Used by shortFileName so non-password tokens in filenames stay untouched.
func redactRawDSNPasswordSpans(s string) [][2]int {
	var spans [][2]int
	valEnd := 0
	for _, m := range redactRawDSNPwKey.FindAllStringIndex(s, -1) {
		if m[0] < valEnd {
			continue
		}
		valStart, end, _ := scanFallbackValue(s, m[1], ";& \t\n\r\v\f")
		if end == valStart {
			continue
		}
		spans = append(spans, [2]int{valStart, end})
		valEnd = end
	}
	return spans
}

// maskSpans returns s with each span replaced by "xxxxx". Overlapping
// and adjacent spans are merged first, so they get a single mask.
func maskSpans(s string, spans [][2]int) string {
	return replaceSpans(s, spans, "xxxxx")
}

// replaceSpans returns s with each span replaced by repl. Overlapping
// and adjacent spans are merged first, so they get a single replacement.
func replaceSpans(s string, spans [][2]int, repl string) string {
	if len(spans) == 0 {
		return s
	}
	slices.SortFunc(spans, func(a, b [2]int) int { return cmp.Compare(a[0], b[0]) })
	var sb strings.Builder
	last := 0 // End of the text already written to sb.
	cur := spans[0]
	flush := func() {
		sb.WriteString(s[last:cur[0]])
		sb.WriteString(repl)
		last = cur[1]
	}
	for _, sp := range spans[1:] {
		if sp[0] <= cur[1] {
			cur[1] = max(cur[1], sp[1])
			continue
		}
		flush()
		cur = sp
	}
	flush()
	sb.WriteString(s[last:])
	return sb.String()
}

// A leading placeholder can supply the scheme, origin or entire URL.
// Apply HTTP query masking before expansion in all three cases.
func hasPlaceholderPrefix(base string, sentinels []string) bool {
	return len(sentinels) > 0 && strings.HasPrefix(base, sentinels[0])
}

func isHTTPBase(base string, sentinels []string) bool {
	return hasHTTPScheme(base) || hasPlaceholderPrefix(base, sentinels)
}

// isSecretURLParam also recognizes signed HTTP request credentials. Scope
// these names to HTTP so a database parameter such as key stays readable.
//
// The value of ClickHouse's http_proxy is a URL that can have a password. If
// the password has an unescaped delimiter in it, or "@host" is missing,
// hasEmbeddedUserinfo doesn't find it.
func isSecretURLParam(key string, httpURL bool) bool {
	if strings.EqualFold(key, "http_proxy") {
		return true
	}
	if httpURL {
		switch strings.ToLower(key) {
		case "key", "api-key", "x-api-key", "subscription-key", "sig", "signature", "security-token",
			"awsaccesskeyid", "x-amz-signature", "x-amz-credential", "x-amz-security-token", "x-amz-s3session-token",
			"x-goog-signature", "x-goog-credential",
			"x-oss-signature", "x-oss-credential", "x-oss-security-token":
			return true
		}
	}
	return IsSecretQueryParam(key)
}

// IsSecretQueryParam reports whether the URL query parameter key
// conventionally carries a secret value in driver connection strings,
// e.g. "password" (sqlserver), "sslpassword" (postgres), "_auth_pass"
// (sqlite3), and the camel-case OAuth keys "clientSecret" and
// "accessToken" (databricks) and "OAuth2Secret" (JDBC). Matching is
// case-insensitive. Boolean toggles that merely mention passwords (e.g.
// mysql's "allowCleartextPasswords") do not match.
func IsSecretQueryParam(key string) bool {
	k := strings.ToLower(key)
	switch k {
	case "password", "passwd", "pwd", "pw", "secret", "token",
		"apikey", "api_key", "access_token", "auth_token",
		"clientsecret", "accesstoken", "oauth2secret":
		return true
	default:
		return strings.HasSuffix(k, "password") ||
			strings.HasSuffix(k, "passwd") ||
			strings.HasSuffix(k, "_pass") ||
			strings.HasSuffix(k, "_secret") ||
			strings.HasSuffix(k, "_token")
	}
}

// StripSecrets returns loc with embedded secrets removed, for use
// where the location must remain valid and completable but must not
// expose secrets, e.g. shell-completion candidates. The userinfo
// password (if any) is dropped ("scheme://alice:pw@host" becomes
// "scheme://alice@host"), and the values of secret-bearing query
// parameters (see IsSecretQueryParam) are emptied
// ("?_auth_pass=hunter2" becomes "?_auth_pass="). An HTTP URL also loses
// its username, unless that's a placeholder. For a location that Redact
// masks in full, StripSecrets returns an empty string, because it can't tell
// which part of the location is the password. Otherwise, stripping is purely
// textual: non-secret portions of loc, including escaping and query
// parameter order, are preserved byte-for-byte.
//
// StripSecrets differs from Redact, which masks secrets with a fixed
// "xxxxx" string for display: a masked location accepted as a
// completion candidate would silently create a source with a bogus
// password, so here the secret is removed instead.
//
// A ${scheme:path} placeholder is not itself a secret (it's the text
// stored in config), so a password or query value consisting entirely
// of placeholders passes through verbatim. Mixed literal/placeholder
// values are dropped like any literal secret.
func StripSecrets(loc string) string {
	sw, ok := swapSentinels(loc, true)
	if !ok {
		// No parseable placeholders, or no non-colliding sentinels found
		// (astronomically unlikely). Strip without placeholder
		// preservation: placeholder-valued passwords get dropped along
		// with literal ones, which leaks nothing.
		return stripSecretsRaw(loc, nil)
	}
	// Restore surviving sentinels. Sentinels dropped by stripping
	// (mixed literal/placeholder secrets) are simply absent.
	stripped, ok := sw.restore(stripSecretsRaw(sw.swapped, sw.pure))
	if !ok {
		// Restoring failed. Strip without placeholder preservation, as
		// above.
		return stripSecretsRaw(loc, nil)
	}
	return stripped
}

// stripSecretsRaw implements StripSecrets on a location whose
// ${scheme:path} placeholders (if any) have been replaced with the
// given sentinels. A password or query value composed entirely of
// sentinels is a placeholder template, not a literal secret, and is
// left intact. An unencoded '#' does not end a secret parameter value,
// and any remaining text after '#' is scanned for credential keys as
// untrusted input.
func stripSecretsRaw(loc string, sentinels []string) string {
	if loc == "" {
		return loc
	}
	scheme, rest, hasColon := strings.Cut(loc, ":")
	fileDB := hasColon && isFileDBScheme(scheme)
	bareFileDB := fileDB && !strings.HasPrefix(rest, "//")
	if bareFileDB && (strings.HasPrefix(rest, "/") || windowsDriveRoot.MatchString(rest) || hasDotRelativePrefix(rest)) {
		return replaceSpans(loc, secretQueryAndFragmentSpans(loc, sentinels, false), "")
	}
	if !hasURLScheme(loc) {
		if stripped, ok := stripSecretsDSN(loc, drivertype.None, sentinels); ok {
			return stripped
		}
	}
	if hasAmbiguousUserinfo(loc, sentinels) {
		return ""
	}
	if start, _, at, ok := httpUserinfo(loc); ok && len(httpUsernameSpans(loc, sentinels)) > 0 {
		loc = loc[:start] + loc[at+1:]
	}
	loc = stripUserinfoPassword(loc, sentinels)
	return replaceSpans(loc, secretQueryAndFragmentSpans(loc, sentinels, hasURLScheme(loc)), "")
}

// stripUserinfoPassword drops the ":password" portion of loc's
// userinfo, if present. A password composed entirely of sentinels is
// kept.
func stripUserinfoPassword(loc string, sentinels []string) string {
	schemeIdx := strings.Index(loc, "://")
	if schemeIdx < 0 {
		return loc
	}
	authority := loc[schemeIdx+3:]
	if end := strings.IndexAny(authority, "/?#"); end >= 0 {
		authority = authority[:end]
	}
	at := strings.LastIndexByte(authority, '@')
	if at < 0 {
		return loc
	}
	userinfo := authority[:at]
	colon := strings.IndexByte(userinfo, ':')
	if colon < 0 {
		return loc
	}
	if isOnlySentinels(userinfo[colon+1:], sentinels) {
		return loc
	}
	i := schemeIdx + 3
	return loc[:i+colon] + loc[i+at:]
}

// replaceSecretQueryValues sets the value of each secret-bearing
// key=value pair (per isSecretURLParam) in the raw query string to
// newValue, preserving pair order and the escaping of untouched pairs.
// Values composed entirely of sentinels are kept, as are empty values.
func replaceSecretQueryValues(query, newValue string, sentinels []string, httpURL bool) string {
	return replaceSpans(query, urlSecretQueryValueSpans(query, 0, sentinels, httpURL, true), newValue)
}

// unescapeQueryKey trims raw spaces before decoding, as Postgres does.
func unescapeQueryKey(key string) string {
	key = strings.Trim(key, " ")
	if decoded, err := url.QueryUnescape(key); err == nil {
		return decoded
	}
	return key
}

// isOnlySentinels reports whether s is non-empty and composed entirely
// of strings from sentinels.
func isOnlySentinels(s string, sentinels []string) bool {
	if s == "" || len(sentinels) == 0 {
		return false
	}
	for _, sentinel := range sentinels {
		s = strings.ReplaceAll(s, sentinel, "")
	}
	return s == ""
}

// MergeQuery returns loc with the given query params set, replacing
// any existing values for the same keys. Other query params are
// preserved. loc must be parseable by net/url and have a scheme:
// driver-native DSN forms that net/url cannot parse (e.g. mysql's
// "user@tcp(host)/db" shape) must not be passed here, and locations
// bearing secret placeholders are the caller's responsibility to
// exclude.
func MergeQuery(loc string, params url.Values) (string, error) {
	if len(params) == 0 {
		return loc, nil
	}
	u, err := url.Parse(loc)
	if err != nil {
		return "", errz.Wrapf(httpz.URLErrorReason(err), "merge query: invalid location: %s",
			maskMalformed(loc))
	}
	if u.Scheme == "" {
		// url.Parse accepts bare file paths; without a scheme there is
		// no URL to merge query params into.
		return "", errz.New("merge query: location has no scheme")
	}
	q := u.Query()
	for k, vs := range params {
		q.Del(k)
		for _, v := range vs {
			q.Add(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}
