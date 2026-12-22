// Package location contains functionality related to source location.
package location

// NOTE: This package contains code from several eras. There's a bunch of
// overlap and duplication. It should be consolidated.

import (
	"cmp"
	"errors"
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
func HasAmbiguousUserinfo(loc string) bool {
	// Ignore delimiters inside a password placeholder such as ${file:/dir/pw}.
	if strings.Contains(loc, "${") {
		if masked, err := secret.ReplaceRefs(loc, func(int, secret.Ref) string { return "x" }); err == nil {
			loc = masked
		}
	}
	return hasAmbiguousUserinfo(loc)
}

// hasAmbiguousUserinfo checks literal text or a template with its placeholders masked.
func hasAmbiguousUserinfo(loc string) bool {
	scheme, rest, ok := strings.Cut(loc, "://")
	if !ok || scheme == "sqlite3" || scheme == "duckdb" {
		return false
	}

	end := strings.IndexAny(rest, "/?#")
	if end < 0 || !strings.Contains(rest[:end], ":") {
		return false
	}
	authority := rest[:end]
	if hasIPv6Host(authority) {
		return false
	}
	tail := rest[end:]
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
	if hasAmbiguousUserinfo(loc) {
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
		// A file name has no query, so redactBestEffort's query masking
		// doesn't apply: it would turn "report;token=summary.csv" into
		// "report;token=xxxxx".
		spans := append(redactRawUserinfoSpans(name), redactRawDSNPasswordSpans(name, 0, nil)...)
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
			return nil, errz.Errorf("parse location: invalid scheme: %s", redactBestEffort(loc))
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
		// dburl's error may embed the raw input URL with inline
		// credentials. Wrap with a redacted-loc message instead of
		// surfacing dburl's err verbatim.
		return nil, errz.Errorf("parse location: invalid: %s", redactBestEffort(loc))
	}

	fields.Scheme = u.OriginalScheme
	fields.DSN = u.DSN
	fields.User = u.User.Username()
	fields.Pass, _ = u.User.Password()
	fields.Hostname = u.Hostname()
	if u.Port() != "" {
		fields.Port, err = strconv.Atoi(u.Port())
		if err != nil {
			return nil, errz.Wrapf(err, "parse location: invalid port {%s}: %s", u.Port(),
				redactBestEffort(loc))
		}
	}

	switch fields.Scheme {
	default:
		return nil, errz.Errorf("parse location: invalid scheme: %s", redactBestEffort(loc))
	case "sqlserver":
		fields.DriverType = drivertype.MSSQL

		u2, err := url.ParseRequestURI(loc)
		if err != nil {
			// url.Error embeds the raw input URL, which may carry inline
			// credentials. See parseRqlite.
			if uerr, ok := errors.AsType[*url.Error](err); ok {
				err = uerr.Err
			}
			return nil, errz.Wrapf(err, "parse location: %s", redactBestEffort(loc))
		}

		vals, err := url.ParseQuery(u2.RawQuery)
		if err != nil {
			return nil, errz.Wrapf(err, "parse location: %s", redactBestEffort(loc))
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
	case "oracle":
		fields.DriverType = drivertype.Oracle
		fields.Name = strings.TrimPrefix(u.Path, "/")
	}

	return fields, nil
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
		// url.Error embeds the raw input URL, which may carry inline
		// credentials. Strip that wrapper so only the redacted loc
		// appears in the message, but keep the underlying cause.
		if uerr, ok := errors.AsType[*url.Error](err); ok {
			err = uerr.Err
		}
		return nil, errz.Wrapf(err, "parse location: %s", redactBestEffort(loc))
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
			return nil, errz.Wrapf(err, "parse location: invalid port {%s}: %s", u.Port(),
				redactBestEffort(loc))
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
		return nil, errz.Errorf("parse location: %s", redactBestEffort(loc))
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
// secret-bearing query parameters (see IsSecretQueryParam) masked with
// the same "xxxxx" convention, e.g.
// "sqlite3:///data/app.db?_auth_pass=xxxxx". A URL with ambiguous
// userinfo is masked in full. Otherwise non-secret bytes,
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
	return withPlaceholdersPreserved(loc, redactRaw)
}

// RedactLiteral is like Redact, but for a location that holds literal
// text rather than a placeholder template, such as a location whose
// placeholders have already been resolved. Text shaped like a
// ${scheme:path} placeholder is treated as literal text, so credentials
// in it are masked like any others.
func RedactLiteral(loc string) string {
	return redactRaw(loc, nil)
}

// RedactForDiagnostics returns a location suitable for errors and logs.
// An HTTP URL retains at most its scheme, host and port because its path
// and query can carry credentials. Other locations use Redact or
// RedactLiteral according to whether loc holds literal bytes.
func RedactForDiagnostics(loc string, literal bool) string {
	if hasHTTPScheme(loc) {
		return httpz.RedactURLString(loc)
	}
	if literal {
		return RedactLiteral(loc)
	}
	return Redact(loc)
}

// withPlaceholdersPreserved applies fn to loc with each ${scheme:path}
// placeholder swapped for a digit-only sentinel, then swaps the
// sentinels that survive fn back to their placeholders. A sentinel that
// fn drops (for example because it sat in the password position) is
// not restored, so its placeholder text is dropped too. fn receives the
// sentinels, or nil when loc has no placeholders.
//
// If loc has no parseable placeholders, fn runs on loc unchanged with nil
// sentinels, and any "${" text is treated like other literal text. If no
// non-colliding sentinels can be found, or a placeholder after a partial
// percent escape can't be restored (see restoreSentinels), fn runs on loc
// with the placeholders swapped for letter tokens instead (see
// withPlaceholderTokens).
func withPlaceholdersPreserved(loc string, fn func(s string, sentinels []string) string) string {
	if !strings.Contains(loc, "${") {
		return fn(loc, nil)
	}
	refs, err := secret.ExtractRefs(loc)
	if err != nil || len(refs) == 0 {
		return fn(loc, nil)
	}

	sentinelled, sentinels, placeholders, ok := swapSentinels(loc, refs)
	if !ok {
		// Couldn't find non-colliding sentinels in the salt-search
		// budget. Astronomically unlikely path.
		return withPlaceholderTokens(loc, refs, fn)
	}
	prefixes := partialEscapePrefixes(sentinelled, sentinels)
	out, ok := restoreSentinels(fn(sentinelled, sentinels), sentinels, placeholders, prefixes)
	if !ok {
		return withPlaceholderTokens(loc, refs, fn)
	}
	return out
}

// withPlaceholderTokens is the fallback for withPlaceholdersPreserved. It
// applies fn to loc with each placeholder swapped for a token of lowercase
// letters, then swaps the tokens that survive fn back to their placeholders.
// fn receives the tokens as its sentinels, so a value made up only of
// placeholders is kept, as on the sentinel path.
//
// fn mustn't see the raw placeholder text: a "#", ":", "/" or "@" in a
// placeholder would move where fn splits the location, and leave a literal
// secret elsewhere in it unmasked. A token has no URL delimiters, and no hex
// digits, so a partial escape before it stays a partial escape and isn't
// decoded with it. If every salt up to maxSaltAttempts gives a token that
// collides with loc's text, each placeholder is shown as "xxxxx" instead.
func withPlaceholderTokens(loc string, refs []secret.Ref, fn func(s string, sentinels []string) string) string {
	tokens := make([]string, len(refs))
	for salt := 0; salt < maxSaltAttempts; salt++ {
		for i := range refs {
			tokens[i] = placeholderToken(salt, i)
		}
		swapped, err := secret.ReplaceRefs(loc, func(i int, _ secret.Ref) string { return tokens[i] })
		if err != nil {
			break
		}
		// Restoring swaps the first match of each token in turn, so a
		// token must occur nowhere else. It mustn't be in loc, including
		// in a placeholder's own text, which is back in the output when
		// a later token is restored. And it must occur exactly once in
		// the swapped text, even with loc's text next to it, and after
		// fn decodes escapes or folds case. Decoding can't change a
		// token, which has no "%", so a copy in the plain swapped text is
		// also a copy in the decoded text.
		decoded := strings.ToLower(decodeEscapes(swapped))
		if slices.ContainsFunc(tokens, func(tok string) bool {
			return strings.Contains(loc, tok) || !occursOnce(decoded, tok)
		}) {
			continue
		}
		out := fn(swapped, tokens)
		for i, ref := range refs {
			out = strings.Replace(out, tokens[i], "${"+ref.Scheme+":"+ref.Path+"}", 1)
		}
		return out
	}

	masked, err := secret.ReplaceRefs(loc, func(int, secret.Ref) string { return "xxxxx" })
	if err != nil {
		return "xxxxx"
	}
	return fn(masked, nil)
}

// placeholderToken returns the token for the i-th placeholder: "zq", salt
// and i spelled in letters, separated by "y", and "qz". The letters used for
// salt and i exclude "q", "y" and "z", so "zq" occurs only at the start of a
// token, and no token occurs inside another. withPlaceholderTokens checks
// each token against the location's text.
func placeholderToken(salt, i int) string {
	return "zq" + spellInLetters(salt) + "y" + spellInLetters(i) + "qz"
}

// spellInLetters spells n in base 15 using letters that are neither hex
// digits nor "q", "y" or "z".
func spellInLetters(n int) string {
	const alphabet = "ghijklmnoprstuv"
	b := []byte{alphabet[n%len(alphabet)]}
	for n /= len(alphabet); n > 0; n /= len(alphabet) {
		b = append(b, alphabet[n%len(alphabet)])
	}
	return string(b)
}

// partialEscapePrefixes returns, for each sentinel in swapped, the partial
// percent escape directly before it: "%", or "%" and one hex digit, as in
// "%2${env:X}". The entry is empty for a sentinel with no such prefix. The
// secret's value completes that escape, so a sentinel there completes it
// instead, and formatting that decodes the escape changes the sentinel (see
// restoreSentinels).
func partialEscapePrefixes(swapped string, sentinels []string) []string {
	prefixes := make([]string, len(sentinels))
	for i, sen := range sentinels {
		j := strings.Index(swapped, sen)
		switch {
		case j >= 1 && swapped[j-1] == '%':
			prefixes[i] = "%"
		case j >= 2 && swapped[j-2] == '%' && isHexDigit(swapped[j-1]):
			prefixes[i] = swapped[j-2 : j]
		}
	}
	return prefixes
}

// isHexDigit reports whether c is a hexadecimal digit.
func isHexDigit(c byte) bool {
	return ('0' <= c && c <= '9') || ('a' <= c && c <= 'f') || ('A' <= c && c <= 'F')
}

// restoreSentinels swaps the first match of each sentinel in s back to its
// placeholder. A sentinel that isn't in s, because formatting dropped it, is
// skipped. prefixes are from partialEscapePrefixes.
//
// If any sentinel has a partial escape prefix, ok is false unless formatting
// kept each prefixed sentinel right after its prefix (in either case, since
// formatting can re-escape "%a" as "%A"), and left no trace of any sentinel
// it dropped. Formatting that decodes the escape takes the sentinel's first
// digits with it (gh2095): "%4" and "9" decode to "I", leaving the
// sentinel's other digits, and "%3" and "9" decode to "9", which rebuilds
// the sentinel but loses the "%3". A copy of a sentinel, spelled elsewhere
// by decoded text and the start of the next sentinel, isn't right after the
// prefix, or, if decoding happens to put the prefix there too, leaves the
// next sentinel's remnant behind.
//
// The check is on the formatted text, so it can't tell an escape decoded
// from the location's own text from the partial escape. Short shows
// "db%253%3${env:X}" as "db%3${env:X}", one "%3" short.
//
// Without a partial escape prefix, sentinels are restored as they are.
func restoreSentinels(s string, sentinels, placeholders, prefixes []string) (restored string, ok bool) {
	partial := slices.ContainsFunc(prefixes, func(p string) bool { return p != "" })
	for i, sen := range sentinels {
		j := strings.Index(s, sen)
		switch {
		case j < 0 && partial && strings.Contains(s, sentinelRemnant(sen)):
			return "", false
		case j < 0:
			continue
		case prefixes[i] != "" && !hasSuffixFold(s[:j], prefixes[i]):
			return "", false
		}
		s = s[:j] + placeholders[i] + s[j+len(sen):]
	}
	return s, true
}

// sentinelRemnant returns the part of sentinel after its opening "9999": the
// salt, the index and the closing "9999". It is what's left of the sentinel
// when other text borrows or consumes its first digits.
func sentinelRemnant(sentinel string) string {
	return sentinel[4:]
}

// percentEscape matches one valid URL percent-escape.
var percentEscape = regexp.MustCompile(`%[[:xdigit:]]{2}`)

// maxSaltAttempts bounds the salt search of pickSentinelsFrom and
// swapSentinels.
const maxSaltAttempts = 1000

// swapSentinels swaps each of loc's placeholder references refs, which must
// be secret.ExtractRefs(loc), for a digit-only sentinel (see
// pickSentinelsFrom), at the reference's parsed position, so a $$-escaped
// copy of a placeholder (literal text) is left alone. It returns the result,
// the sentinels and the placeholder text of each reference, to restore after
// formatting by replacing each sentinel's first match.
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
//   - The whole sentinel occurs at most once in the URL-decoded result, so
//     decoding, as of "%39", can't form another copy. Decoding can consume a
//     sentinel's first digits, as in "%2" followed by a sentinel, so the
//     decoded result may hold no copy.
//
// It returns ok=false if the salt search fails.
func swapSentinels(loc string, refs []secret.Ref) (swapped string, sentinels, placeholders []string, ok bool) {
	for salt := 0; salt < maxSaltAttempts; salt++ {
		if sentinels, salt, ok = pickSentinelsFrom(loc, len(refs), salt); !ok {
			return "", nil, nil, false
		}
		var err error
		if swapped, err = secret.ReplaceRefs(loc, func(i int, _ secret.Ref) string {
			return sentinels[i]
		}); err != nil {
			return "", nil, nil, false
		}
		decoded := decodeEscapes(swapped)
		if !slices.ContainsFunc(sentinels, func(sen string) bool {
			return !occursOnce(swapped, sen[2:]) || !occursAtMostOnce(decoded, sen)
		}) {
			placeholders = make([]string, len(refs))
			for i, ref := range refs {
				placeholders[i] = "${" + ref.Scheme + ":" + ref.Path + "}"
			}
			return swapped, sentinels, placeholders, true
		}
	}
	return "", nil, nil, false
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

// redactRaw is the underlying URL/DSN redactor. It masks the userinfo
// password and then the values of secret-bearing query parameters.
// When Redact has swapped the location's ${scheme:path} placeholders for
// sentinels, it passes them here so that a query value composed entirely
// of sentinels is recognized as a placeholder template, not a literal
// secret, and left intact. On the fallback path (see withPlaceholderTokens)
// the sentinels are letter tokens instead. sentinels is nil when loc has
// no placeholders to preserve.
func redactRaw(loc string, sentinels []string) string {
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
		if redacted, ok := redactSchemelessDSN(loc, sentinels); ok {
			return redacted
		}
	}
	if hasAmbiguousUserinfo(loc) {
		return "xxxxx"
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

	return maskSecretQueryParams(redacted, sentinels)
}

// isDBURLDatabaseScheme looks up registered schemes and aliases without
// parsing the URL or resolving file paths.
func isDBURLDatabaseScheme(scheme string) bool {
	base, _, _ := strings.Cut(strings.ToLower(scheme), "+")
	driver, _ := dburl.SchemeDriverAndAliases(base)
	return driver != "" && driver != "file"
}

// maskSecretQueryParams masks the value of each secret-bearing query
// parameter in loc (per IsSecretQueryParam) with "xxxxx", preserving
// non-secret bytes verbatim. A URL fragment is preserved: per URL
// syntax an unencoded '#' always starts the fragment, so it is carved
// off before query processing lest it be swallowed by a masked value.
func maskSecretQueryParams(loc string, sentinels []string) string {
	head, frag, hasFrag := strings.Cut(loc, "#")
	base, query, hasQuery := strings.Cut(head, "?")
	masked := base
	if hasQuery {
		masked += "?" + replaceSecretQueryValues(query, "xxxxx", sentinels)
	}
	if hasFrag {
		masked += "#" + frag
	}
	return masked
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

// redactSchemelessDSN handles native MySQL syntax and overlapping keyword
// DSNs. In native MySQL syntax, the last slash introduces the database
// name and the last '@' before it ends userinfo. The query starts after
// the database separator, and '#' is ordinary password and query data.
func redactSchemelessDSN(loc string, sentinels []string) (string, bool) {
	colon, at, dbStart, ok := mysqlDSNBounds(loc)
	if !ok {
		return "", false
	}
	user := loc[:colon]
	// Preserve keyword field boundaries even if a server's port
	// separator also looks like a password separator.
	if hasKeywordDSNFields(loc[:at], len(user)) {
		spans := slices.DeleteFunc(redactRawUserinfoSpans(loc), func(span [2]int) bool {
			return span[0] == len(user)+1
		})
		spans = append(spans, redactKeywordValueSpans(loc, 0, sentinels)...)
		return maskSecretQueryParams(maskSpans(loc, spans), sentinels), true
	}

	return maskSpans(loc, mysqlDSNSpans(loc, colon, at, dbStart, sentinels)), true
}

func mysqlDSNSpans(loc string, colon, at, dbStart int, sentinels []string) [][2]int {
	spans := [][2]int{{colon + 1, at}}
	if base, query, ok := strings.Cut(loc[dbStart:], "?"); ok {
		spans = append(spans, urlSecretQueryValueSpans(query, dbStart+len(base)+1, sentinels)...)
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

// hasKeywordDSNFields distinguishes keyword DSNs from native MySQL
// userinfo. An equals sign alone can be part of a username. A
// semicolon-delimited assignment or a secret assignment before the
// username's colon gives the keyword syntax precedence.
func hasKeywordDSNFields(userinfo string, colon int) bool {
	if !strings.Contains(userinfo[:colon], "=") {
		return false
	}
	if len(redactKeywordValueSpans(userinfo[:colon+1], 0, nil)) > 0 {
		return true
	}
	_, fields, _ := strings.Cut(userinfo, ";")
	if redactRawDSNPw.MatchString(fields) {
		return true
	}
	for field := range strings.SplitSeq(fields, ";") {
		key, _, assigned := strings.Cut(field, "=")
		key = strings.TrimSpace(key)
		if assigned && key != "" && !strings.ContainsAny(key, `:/\?#@&`) {
			return true
		}
	}
	return false
}

// redactRawDSNPw masks "PWD=value" / "password=value" style key/value
// pairs used in ODBC, ADO.NET, and other ;-delimited connection
// strings. Case-insensitive; stops at ; & or whitespace.
var redactRawDSNPw = regexp.MustCompile(`(?i)(\b(?:pwd|password|passwd|pw)\s*=)\s*[^;&\s]+`)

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

// redactRawQueryKey matches the "key=" of a "key=value" pair after a
// '?', '&' or ';' separator, capturing the key. It stops at the '=', so
// it never consumes a value, and a value with an embedded "?key=" can't
// hide the pair that follows it.
var redactRawQueryKey = regexp.MustCompile(`[?&;]([^=?&;#]+)=`)

// redactBestEffort applies regex-based credential masking to inputs
// that the structured parsers (url.ParseRequestURI / dburl.Parse) could
// not handle, for use in error messages. It catches the URL userinfo
// "user:pw@" pattern, the common DSN/ODBC "PWD=value" form, and the
// value of any query parameter that IsSecretQueryParam reports as
// secret, such as "?sslpassword=value". Other credential-bearing shapes
// will pass through unmasked: when that matters, fix the upstream
// parser, don't rely on this. The goal is "don't leak inline passwords
// in error messages and log lines when the loc is malformed enough that
// the structured redactors give up".
//
// A malformed location's query may not start where a URL parser would
// put it, so this looks for secret "key=value" pairs anywhere in loc,
// path and fragment included. That can mask text that isn't a secret,
// which is the safe failure for an error message. For display, use
// redactBestEffortDisplay.
func redactBestEffort(loc string) string {
	spans := redactRawUserinfoSpans(loc)
	spans = append(spans, redactKeywordValueSpans(loc, 0, nil)...)
	return maskSpans(loc, spans)
}

// redactBestEffortDisplay is redactBestEffort for display, as in Redact
// and Short. If loc's ${scheme:path} placeholders have been swapped for
// sentinels (see withPlaceholdersPreserved), sentinels holds them, and
// a secret value made up entirely of sentinels is kept, so its
// placeholders survive.
//
// A URL (see hasURLScheme) is read by URL rules, the way Redact's own
// query masking reads it: the query is the text after the first '?', up
// to any '#', split into pairs on '&', each split at its first '='. So
// "?caption=a?token=b" has only the key "caption", and a fragment such
// as "#section?token=overview" is shown as is. The DSN "PWD=value"
// pattern applies only before the query, where it can't stop at the
// end of a query value, and its value stops at '/', '?', '#' and '@'.
//
// Any other loc, such as an ODBC-style "Server=...;PWD=..." string,
// follows no URL rules, so it gets redactBestEffort's broad scans, even
// if it contains a URL, as in "...;PWD=a/b;Url=http://x". The URL
// pattern for "PWD=value" would stop at the '/' in "a/b".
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

	return maskSpans(loc, append(spans, urlDisplaySpans(loc, sentinels)...))
}

// urlDisplaySpans finds password assignments in the URL path and secret
// query values. The same rules apply to URLs embedded in a DSN field.
func urlDisplaySpans(loc string, sentinels []string) [][2]int {
	var spans [][2]int
	head, _, _ := strings.Cut(loc, "#")
	beforeQuery, query, hasQuery := strings.Cut(head, "?")
	for _, m := range redactRawURLPathDSNPw.FindAllStringSubmatchIndex(beforeQuery, -1) {
		if !isOnlySentinels(strings.TrimSpace(beforeQuery[m[3]:m[1]]), sentinels) {
			spans = append(spans, [2]int{m[3], m[1]})
		}
	}
	if hasQuery {
		spans = append(spans, urlSecretQueryValueSpans(query, len(beforeQuery)+1, sentinels)...)
	}
	return spans
}

// redactKeywordValueSpans finds both secret parameters and password
// assignments in the original text so a mask cannot hide another match.
func redactKeywordValueSpans(s string, offset int, sentinels []string) [][2]int {
	spans := redactRawSecretQueryValueSpans(s, offset, sentinels)
	return append(spans, redactRawDSNPasswordSpans(s, offset, sentinels)...)
}

// urlSecretQueryValueSpans returns the value span of each secret pair in
// query, a URL query without its leading '?', read as
// replaceSecretQueryValues reads it: pairs split on '&', each split at
// its first '=', with surrounding spaces removed from the key before
// unescaping. Empty values and values made up entirely of sentinels are
// skipped. The offset is the position of query in the string being masked.
func urlSecretQueryValueSpans(query string, offset int, sentinels []string) [][2]int {
	var spans [][2]int
	pairStart := offset
	for _, pair := range strings.Split(query, "&") {
		k, v, ok := strings.Cut(pair, "=")
		if ok && v != "" && !isOnlySentinels(v, sentinels) {
			if IsSecretQueryParam(unescapeQueryKey(k)) {
				valStart := pairStart + len(k) + 1
				spans = append(spans, [2]int{valStart, valStart + len(v)})
			}
		}
		pairStart += len(pair) + 1
	}
	return spans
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
// follows a '?', '&' or ';', and its value runs to the next '&', ';' or
// '#'. The key is trimmed and unescaped before the check, so
// "ssl%70assword" counts as "sslpassword". The spans are offset by
// offset, the position of s in the string being masked.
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
		end := len(s)
		if i := strings.IndexAny(s[m[1]:], "&;#"); i >= 0 {
			end = m[1] + i
		}
		if end == m[1] || isOnlySentinels(s[m[1]:end], sentinels) {
			continue
		}
		spans = append(spans, [2]int{offset + m[1], offset + end})
		valEnd = end
	}
	return spans
}

// redactRawDSNPasswordSpans returns the value span of each
// redactRawDSNPw match in s, unless the value is made up entirely of
// sentinels. The spans are offset by the position of s in the masked string.
func redactRawDSNPasswordSpans(s string, offset int, sentinels []string) [][2]int {
	var spans [][2]int
	for _, m := range redactRawDSNPw.FindAllStringSubmatchIndex(s, -1) {
		// Group 1 is the "key=" prefix; the value is the rest.
		if isOnlySentinels(strings.TrimSpace(s[m[3]:m[1]]), sentinels) {
			continue
		}
		spans = append(spans, [2]int{offset + m[3], offset + m[1]})
	}
	return spans
}

// maskSpans returns s with each span replaced by "xxxxx". Overlapping
// and adjacent spans are merged first, so they get a single mask.
func maskSpans(s string, spans [][2]int) string {
	if len(spans) == 0 {
		return s
	}
	slices.SortFunc(spans, func(a, b [2]int) int { return cmp.Compare(a[0], b[0]) })
	var sb strings.Builder
	last := 0 // End of the text already written to sb.
	cur := spans[0]
	flush := func() {
		sb.WriteString(s[last:cur[0]])
		sb.WriteString("xxxxx")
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
// ("?_auth_pass=hunter2" becomes "?_auth_pass="). Stripping is purely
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
	refs, err := secret.ExtractRefs(loc)
	if err != nil || len(refs) == 0 {
		return stripSecretsRaw(loc, nil)
	}
	sentinelled, sentinels, placeholders, ok := swapSentinels(loc, refs)
	if !ok {
		// No non-colliding sentinels found (astronomically unlikely).
		// Strip without placeholder preservation: placeholder-valued
		// passwords get dropped along with literal ones, which leaks
		// nothing.
		return stripSecretsRaw(loc, nil)
	}
	stripped := stripSecretsRaw(sentinelled, sentinels)
	// Restore surviving sentinels. Sentinels dropped by stripping
	// (mixed literal/placeholder secrets) are simply absent. Stripping
	// removes whole values as text and never changes a sentinel, so a
	// partial escape before one doesn't matter here (see
	// restoreSentinels).
	for i := range refs {
		stripped = strings.Replace(stripped, sentinels[i], placeholders[i], 1)
	}
	return stripped
}

// stripSecretsRaw implements StripSecrets on a location whose
// ${scheme:path} placeholders (if any) have been replaced with the
// given sentinels. A password or query value composed entirely of
// sentinels is a placeholder template, not a literal secret, and is
// left intact. A URL fragment is preserved verbatim: per URL syntax
// an unencoded '#' always starts the fragment, so it is carved off
// before query processing lest it be swallowed by a blanked value.
func stripSecretsRaw(loc string, sentinels []string) string {
	loc, frag, hasFrag := strings.Cut(loc, "#")
	base, query, hasQuery := strings.Cut(loc, "?")
	base = stripUserinfoPassword(base, sentinels)
	stripped := base
	if hasQuery {
		stripped += "?" + replaceSecretQueryValues(query, "", sentinels)
	}
	if hasFrag {
		stripped += "#" + frag
	}
	return stripped
}

// stripUserinfoPassword drops the ":password" portion of base's
// userinfo, if present. base must not contain a query string. A
// password composed entirely of sentinels is kept.
func stripUserinfoPassword(base string, sentinels []string) string {
	schemeIdx := strings.Index(base, "://")
	if schemeIdx < 0 {
		return base
	}
	authority := base[schemeIdx+3:]
	if end := strings.IndexByte(authority, '/'); end >= 0 {
		authority = authority[:end]
	}
	at := strings.LastIndexByte(authority, '@')
	if at < 0 {
		return base
	}
	userinfo := authority[:at]
	colon := strings.IndexByte(userinfo, ':')
	if colon < 0 {
		return base
	}
	if isOnlySentinels(userinfo[colon+1:], sentinels) {
		return base
	}
	i := schemeIdx + 3
	return base[:i+colon] + base[i+at:]
}

// replaceSecretQueryValues sets the value of each secret-bearing
// key=value pair (per IsSecretQueryParam) in the raw query string to
// newValue, preserving pair order and the escaping of untouched pairs.
// Values composed entirely of sentinels are kept, as are empty values.
// StripSecrets passes newValue="" (the location stays reusable);
// Redact passes the "xxxxx" display mask.
func replaceSecretQueryValues(query, newValue string, sentinels []string) string {
	pairs := strings.Split(query, "&")
	for i, pair := range pairs {
		k, v, ok := strings.Cut(pair, "=")
		if !ok || v == "" {
			continue
		}
		if !IsSecretQueryParam(unescapeQueryKey(k)) {
			continue
		}
		if isOnlySentinels(v, sentinels) {
			continue
		}
		pairs[i] = k + "=" + newValue
	}
	return strings.Join(pairs, "&")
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
		// url.Error embeds the raw input (which may carry inline
		// credentials); strip the wrapper and redact the loc.
		if uerr, ok := errors.AsType[*url.Error](err); ok {
			err = uerr.Err
		}
		return "", errz.Wrapf(err, "merge query: invalid location: %s",
			redactBestEffort(loc))
	}
	if u.Scheme == "" {
		// url.Parse accepts bare file paths; without a scheme there is
		// no URL to merge query params into.
		return "", errz.Errorf("merge query: location has no scheme: %s",
			redactBestEffort(loc))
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
