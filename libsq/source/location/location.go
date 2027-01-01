// Package location contains functionality related to source location.
package location

// NOTE: This package contains code from several eras. There's a bunch of
// overlap and duplication. It should be consolidated.

import (
	"cmp"
	"fmt"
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
// location pipeline: IsSQL, ParseFields, and munging all compare scheme
// prefixes case-sensitively, so an off-case spelling like "SQLITE3:" is
// not a DSN sq recognizes and must be left as an ordinary filename (which
// isFpath then absolutizes).
func isFileDBScheme(scheme string) bool {
	return fileDBSchemes[scheme]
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

func containsAtSign(s string) bool {
	return strings.Contains(s, "@") || strings.Contains(s, "%40")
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

// ParseFields parses a location string, returning a Fields instance representing
// the decomposition of the location. On return the Fields.DriverType field
// may not be set: further processing may be required.
func ParseFields(loc string) (*Fields, error) {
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

	if scheme, rest, ok := cutObjectStore(loc); ok {
		// DriverType is left unset, so that the file extension determines the
		// driver.
		rest = rest[:indexFrom(rest, 0, "?#")]
		bucket, key, _ := strings.Cut(rest, "/")
		if bucket = bucket[strings.LastIndexByte(bucket, '@')+1:]; bucket == "" {
			return nil, errz.New("parse location: object store URL has no bucket")
		}
		fields.Scheme = scheme
		fields.Hostname = bucket
		fields.Name, fields.Ext = urlPathNameExt("/" + key)
		return fields, nil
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

		u2, err := url.Parse(loc)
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
			u2, err := url.Parse(loc)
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

// parseError returns the error for a loc that ParseFields can't parse because of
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

	fields.Name, fields.Ext = urlPathNameExt(u.Path)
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
	// ParseRequestURI reads a "#" as path text. A fragment can be a secret, and a name is shown.
	name, _, _ := strings.Cut(u.Path, "#")
	fields.Name = strings.TrimPrefix(name, "/")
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

// Kind is an enumeration of the various kinds of source location.
type Kind string

const (
	KindStdin   = "stdin"
	KindFile    = "local_file"
	KindSQL     = "sql"
	KindHTTP    = "http_file"
	KindUnknown = "unknown"
)

// KindOf returns the kind of loc, or KindUnknown if it
// can't be determined.
func KindOf(loc string) Kind {
	switch {
	case loc == "@stdin":
		// Convention: the "location" of stdin is always "@stdin"
		return KindStdin
	case IsSQL(loc):
		return KindSQL
	case hasHTTPScheme(loc):
		return KindHTTP
	default:
	}

	if _, err := filepath.Abs(loc); err != nil {
		return KindUnknown
	}
	return KindFile
}

// objectStoreSchemes are the URL schemes of the object stores that DuckDB
// reads directly: s3, s3a, s3n, gs, gcs, r2 and hf via its httpfs extension,
// and az, azure and abfss via its azure extension.
var objectStoreSchemes = map[string]struct{}{
	"s3": {}, "s3a": {}, "s3n": {}, "gs": {}, "gcs": {}, "r2": {}, "hf": {},
	"az": {}, "azure": {}, "abfss": {},
}

// IsObjectStore returns true if loc is an object-store URL, such as s3://bucket/key.parquet. Case
// doesn't matter in the scheme. Package files can't read such a location: only a driver that gives
// it to DuckDB can.
func IsObjectStore(loc string) bool {
	_, _, ok := cutObjectStore(loc)
	return ok
}

// cutObjectStore returns the scheme of an object-store URL in lower case, and what follows its
// "://". It returns false if loc isn't one. The rest isn't parsed as a URL, because to DuckDB it's a
// bucket and a key, and a "%" in the key is literal.
func cutObjectStore(loc string) (scheme, rest string, ok bool) {
	scheme, rest, ok = strings.Cut(loc, "://")
	if !ok {
		return "", "", false
	}
	scheme = strings.ToLower(scheme)
	if _, ok = objectStoreSchemes[scheme]; !ok {
		return "", "", false
	}
	return scheme, rest, true
}

// urlPathNameExt returns the base name of the URL path p, without its
// extension, and the extension. For "/path/to/sakila.xlsx" it returns
// "sakila" and ".xlsx".
func urlPathNameExt(p string) (name, ext string) {
	name = path.Base(p)
	ext = path.Ext(name)
	return name[:len(name)-len(ext)], ext
}

// IsURL returns true if t is KindHTTP or KindSQL.
func (t Kind) IsURL() bool {
	return t == KindHTTP || t == KindSQL
}

func hasHTTPScheme(loc string) bool {
	scheme, _, ok := strings.Cut(loc, "://")
	return ok && (strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https"))
}

// withPlaceholdersPreserved returns fn(loc), in which each placeholder that fn keeps is as it's
// typed, even if there's a delimiter in it. Fn sees each as digits: see swapSentinels. If that can't
// be done, such as if a placeholder is malformed, fn reads loc as it is.
func withPlaceholdersPreserved(loc string, fn func(string) string) string {
	if !strings.Contains(loc, "${") {
		return fn(loc)
	}
	sw, ok := swapSentinels(loc, true)
	if !ok {
		return fn(loc)
	}
	out, ok := sw.restore(fn(sw.swapped))
	if !ok {
		return fn(loc)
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

	// pure holds the sentinels that replaced a placeholder alone, without a
	// partial escape.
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

// isSecretURLParam also recognizes signed HTTP request credentials. Scope
// these names to HTTP so a database parameter such as key stays readable.
func isSecretURLParam(key string, httpURL bool) bool {
	if httpURL {
		switch strings.ToLower(key) {
		case "key", "api-key", "x-api-key", "subscription-key", "sig", "signature", "security-token",
			"awsaccesskeyid", "x-amz-signature", "x-amz-credential", "x-amz-security-token", "x-amz-s3session-token",
			"x-goog-signature", "x-goog-credential",
			"x-oss-signature", "x-oss-credential", "x-oss-security-token",
			"auth", "authorization", "bearer", "code", "credential", "credentials", "hmac", "jwt", "pass", "pat", "session":
			return true
		}
	}
	return IsSecretQueryParam(key)
}

// IsSecretQueryParam reports whether the URL query parameter key
// conventionally carries a secret value in driver connection strings,
// e.g. "password" (sqlserver), "sslpassword" (postgres), "_auth_pass"
// (sqlite3), "s3_secret_access_key" and "azure_storage_connection_string"
// (duckdb), and the camel-case OAuth keys "clientSecret" and
// "accessToken" (databricks) and "OAuth2Secret" (JDBC). Matching is
// case-insensitive. Boolean toggles that merely mention passwords (e.g.
// mysql's "allowCleartextPasswords") do not match.
func IsSecretQueryParam(key string) bool {
	k := strings.ToLower(key)
	switch k {
	// ClickHouse and DuckDB accept proxy URLs that may include a password.
	// Mask the whole value even if the URL has malformed userinfo.
	case "http_proxy", "azure_http_proxy":
		return true
	case "password", "passwd", "pwd", "pw", "secret", "token",
		"apikey", "api_key", "access_token", "auth_token",
		"clientsecret", "accesstoken", "oauth2secret",
		"s3_secret_access_key", "azure_storage_connection_string":
		return true
	default:
		return strings.HasSuffix(k, "password") ||
			strings.HasSuffix(k, "passwd") ||
			strings.HasSuffix(k, "_pass") ||
			strings.HasSuffix(k, "_secret") ||
			strings.HasSuffix(k, "_token")
	}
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
