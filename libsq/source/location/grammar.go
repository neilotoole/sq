package location

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// span is a range of byte offsets in a location's text.
type span struct{ start, end int }

// syntax is the kind of text that a location is.
type syntax uint8

const (
	syntaxPostgresURL syntax = iota
	syntaxPostgresKeywords
	syntaxURL      // read as net/url does
	syntaxADO      // SQL Server's "server=db;password=..."
	syntaxODBC     // SQL Server's "odbc:server=db;password={...}"
	syntaxBigQuery // "bigquery://project/dataset?params"
	syntaxFile     // the path of a file, which can have params for a database
	syntaxHTTP     // the "http://", "https://" or object-store URL of a file, or one with a scheme that sq doesn't know
)

// partKind is the kind of a part of a location.
type partKind uint8

const (
	partUser partKind = iota
	partPassword
	partHost
	partPort
	partDatabase
	partParam    // a URL's param, or a field of a keyword string
	partFragment // what follows the "#" of a URL
	partPath     // the path of a file, or of a file's URL without its first "/"
)

// part is a part of a location. It can be empty, as the password is in
// "postgres://alice:@h". A URL always has a host. It has any other part only if
// it has the delimiter before or, for the user, after it.
type part struct {
	// key is the decoded name of a param or field. But if that sets the user, password,
	// host or database by another name, as "dbname" does, key is what it sets. It's empty
	// for a bare part, unless sq knows its name.
	key    string
	span        // for a param or field, its value, including any quotes
	whole  span // for a param or field, all of it, including its name
	kind   partKind
	class  ParamClass // for a param or field, from its name
	quoted bool       // the value is in quotes or braces, whichever the syntax has
	bare   bool       // a param or field with no "=", or that the library drops. Its span is all of it
}

// parsed is a location's text, split into parts. If err is set, the rest can be
// incomplete.
type parsed struct {
	typ       drivertype.Type // whose grammar this is, which can be from the scheme. See grammarType
	err       *syntaxError
	shape     string // the text, with each byte of a placeholder as NUL
	refs      []span // the placeholders
	parts     []part // in order, without any placeholder that's a whole param or field
	authority span   // a URL's userinfo and hosts. It's zero if the text isn't a URL
	prefix    int    // the end of the placeholders that the text starts with, if it isn't parsed, or 0
	syntax    syntax
	userinfo  bool // a URL that has a user, which can be empty
	bareIPv6  bool // a URL whose host is an IPv6 address without brackets

	// hide is true if the text parses, but a host or port in it could be part of the
	// password: a param replaces a bad host or port, only some hosts have an "@", or
	// an "@" in the authority's hosts isn't encoded. For BigQuery, see parseBigQuery.
	hide bool

	// objectStore is true for the URL of a file in an object store. Its syntax is syntaxHTTP, but a
	// "%" in the path is literal.
	objectStore bool
}

// syntaxError says why a location doesn't parse. It has fixed text, and never
// quotes the location.
type syntaxError struct {
	problem string
	offset  int // -1 if unknown
}

// reason returns the problem, and where it is, if that's known.
func (e *syntaxError) reason() string {
	if e.offset < 0 {
		return e.problem
	}
	return e.problem + " at byte " + strconv.Itoa(e.offset+1)
}

// isURL returns true if p is a URL, not a keyword string.
func (p parsed) isURL() bool {
	switch p.syntax { //nolint:exhaustive
	case syntaxPostgresURL, syntaxURL, syntaxBigQuery, syntaxHTTP:
		return true
	default:
		return false
	}
}

// isKeywords returns true if p is a keyword string, whose fields aren't encoded as those of a URL
// are.
func (p parsed) isKeywords() bool {
	return p.syntax == syntaxPostgresKeywords || p.syntax == syntaxADO || p.syntax == syntaxODBC
}

// IsServer returns true if typ's locations are of a server, not of a file. It returns false for
// drivertype.None, and for a driver that the user defines, which reads files.
func IsServer(typ drivertype.Type) bool {
	switch typ { //nolint:exhaustive
	case drivertype.Pg, drivertype.MSSQL, drivertype.MySQL, drivertype.ClickHouse, drivertype.Oracle,
		drivertype.Rqlite, drivertype.Cassandra, drivertype.Databricks, drivertype.BigQuery:
		return true
	default:
		return false
	}
}

// grammarType returns the driver whose grammar reads d. If d has no type, the scheme says which it
// is. If that doesn't either, it's drivertype.None, and d is read as a URL or the path of a file.
func (d locData) grammarType() drivertype.Type {
	if d.typ != drivertype.None {
		return d.typ
	}
	if IsPostgresURL(d.text) {
		return drivertype.Pg
	}
	if IsObjectStore(d.text) {
		return drivertype.Parquet // No other driver can read it.
	}
	for _, typ := range []drivertype.Type{drivertype.BigQuery, drivertype.SQLite, drivertype.DuckDB} {
		if hasScheme(d.text, string(typ), false) {
			return typ
		}
	}
	for typ, rules := range urlGrammars {
		if hasScheme(d.text, string(typ), rules.anyCase) {
			return typ
		}
	}
	return drivertype.None
}

// parse splits d's text into parts, in the same way as the library that connects
// to it.
//
// If the text starts with a placeholder, nothing after it is parsed, because the
// placeholder can supply anything, including the scheme. But for a file, it's read as the start of
// the path if what follows it starts with a slash, or has no "@".
func (d locData) parse() parsed {
	p := parsed{typ: d.grammarType()}
	p.objectStore = p.typ == drivertype.Parquet && IsObjectStore(d.text)
	switch {
	case p.objectStore:
		p.syntax = syntaxHTTP
	case p.typ == drivertype.None && urlScheme.MatchString(d.text), isDocument(p.typ) && hasHTTPScheme(d.text):
		p.syntax = syntaxHTTP
	case p.typ == drivertype.Pg && IsPostgresURL(d.text):
		p.syntax = syntaxPostgresURL
	case p.typ == drivertype.Pg:
		p.syntax = syntaxPostgresKeywords
	case p.typ == drivertype.BigQuery:
		p.syntax = syntaxBigQuery
	case !IsServer(p.typ):
		p.syntax = syntaxFile
	case p.typ != drivertype.MSSQL || strings.HasPrefix(d.text, "sqlserver://"):
		p.syntax = syntaxURL
	case strings.HasPrefix(d.text, odbcPrefix):
		p.syntax = syntaxODBC
	default:
		p.syntax = syntaxADO
	}

	p.err = p.setShape(d.text, d.resolved)
	if p.syntax == syntaxFile {
		if rest := p.shape[p.prefix:]; !containsAtSign(rest) || rest[0] == '/' || rest[0] == '\\' {
			p.prefix = 0
		}
	}
	if p.err != nil || p.prefix > 0 {
		return p
	}
	switch p.syntax {
	case syntaxPostgresURL:
		p.err = p.parsePostgresURL()
	case syntaxPostgresKeywords:
		p.err = p.parsePostgresKeywords()
	case syntaxURL:
		p.err = p.parseURL(urlGrammars[p.typ])
	case syntaxHTTP:
		isFile := p.objectStore || hasHTTPScheme(d.text)
		p.err = p.parseURL(urlRules{needsHost: isFile, rawPath: p.objectStore})
		if !isFile {
			// The scheme can be part of the login, as in "token123://pw@h". And there can be params before
			// the "?", as in "foo://h;token=x".
			p.hide = p.userinfo || strings.Contains(p.shape[:indexFrom(p.shape, 0, "?#")], "=")
		}
	case syntaxADO:
		p.parseADO()
	case syntaxODBC:
		p.err = p.parseODBC()
	case syntaxBigQuery:
		p.err = p.parseBigQuery()
	case syntaxFile:
		p.err = p.parseFile()
	}
	return p
}

// setShape sets the shape, refs and prefix of p. A delimiter that's inside a
// placeholder isn't in the shape, and offsets in the shape are offsets in text.
func (p *parsed) setShape(text string, resolved bool) *syntaxError {
	if i := strings.IndexByte(text, 0); i >= 0 {
		return &syntaxError{"NUL isn't allowed", i}
	}
	if resolved {
		p.shape = text
		return nil
	}

	refs, err := secret.RefSpans(text)
	if err != nil {
		return &syntaxError{"malformed placeholder", -1}
	}
	shape := []byte(text)
	for _, ref := range refs {
		p.refs = append(p.refs, span{ref[0], ref[1]})
		clear(shape[ref[0]:ref[1]])
		if ref[0] == p.prefix {
			p.prefix = ref[1]
		}
	}
	p.shape = string(shape)
	return nil
}

// addField adds a param of a URL, or a field of a keyword string.
func (p *parsed) addField(name string, value, whole span, quoted bool) {
	loginName := name
	if p.typ != drivertype.Pg { // To pgx, "DBNAME" is another param.
		loginName = strings.ToLower(name)
	}
	p.parts = append(p.parts, part{
		kind:   partParam,
		key:    cmp.Or(loginParams[p.typ][loginName], name),
		class:  ClassifyParam(p.typ, name),
		span:   value,
		whole:  whole,
		quoted: quoted,
	})
}

// addBareField adds a param or field that's at sp and has no "=", or that the library drops. Arg
// name is its name, if it has one.
func (p *parsed) addBareField(name string, sp span) {
	p.addField(name, sp, sp, false)
	pt := &p.parts[len(p.parts)-1]
	pt.bare = true
	if pt.class == ParamUnlisted {
		pt.key = "" // It can be a value, not a name.
	}
}

// isPlaceholders returns true if s, which is part of a shape, is one or more
// placeholders, and nothing else.
func isPlaceholders(s string) bool {
	return s != "" && strings.Trim(s, "\x00") == ""
}
