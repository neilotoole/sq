package location

import (
	"cmp"
	"strings"

	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// span is a range of byte offsets in a location's text.
type span struct{ start, end int }

// syntax is the kind of text that a location is.
type syntax uint8

const (
	syntaxNone syntax = iota // no grammar
	syntaxPostgresURL
	syntaxPostgresKeywords
	syntaxURL // read as net/url does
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
	quoted bool       // the value is in single quotes
	bare   bool       // a param or field with no "=", or that the library drops. Its span is all of it
}

// parsed is a location's text, split into parts. If err is set, the rest can be
// incomplete.
type parsed struct {
	typ       drivertype.Type // whose grammar this is, which can be known from the scheme
	err       *syntaxError
	shape     string // the text, with each byte of a placeholder as NUL
	refs      []span // the placeholders
	parts     []part // in order, without any placeholder that's a whole param or field
	authority span   // a URL's userinfo and hosts
	prefix    int    // the end of the placeholders that the text starts with, or 0
	syntax    syntax
	userinfo  bool // a URL that has a user, which can be empty

	// hide is true if the text parses, but a host or port in it could be part of the
	// password: a param replaces a bad host or port, only some hosts have an "@", or
	// an "@" in the authority's hosts isn't encoded.
	hide bool
}

// syntaxError says why a location doesn't parse. It has fixed text, and never
// quotes the location.
type syntaxError struct {
	problem string
	offset  int // -1 if unknown
}

// isURL returns true if p is a URL, not a keyword string.
func (p parsed) isURL() bool {
	return p.syntax == syntaxPostgresURL || p.syntax == syntaxURL
}

// grammarType returns the driver whose grammar reads d, or drivertype.None if there's
// none. If d has no type, the scheme says which it is.
func (d locData) grammarType() drivertype.Type {
	switch d.typ { //nolint:exhaustive
	case drivertype.Pg, drivertype.MySQL, drivertype.ClickHouse, drivertype.Oracle:
		return d.typ
	case drivertype.MSSQL:
		if strings.HasPrefix(d.text, "sqlserver://") {
			return d.typ // Any other text is a keyword string, which has no grammar yet.
		}
	case drivertype.None:
		if IsPostgresURL(d.text) {
			return drivertype.Pg
		}
		for typ := range urlGrammars {
			if strings.HasPrefix(d.text, string(typ)+"://") {
				return typ
			}
		}
	default:
	}
	return drivertype.None
}

// parse splits d's text into parts, in the same way as the library that connects
// to it. It returns false if there's no grammar for d.
//
// If the text starts with a placeholder, nothing after it is parsed, because the
// placeholder can supply anything, including the scheme.
func (d locData) parse() (parsed, bool) {
	p := parsed{typ: d.grammarType()}
	switch {
	case p.typ == drivertype.None:
		return parsed{}, false
	case p.typ != drivertype.Pg:
		p.syntax = syntaxURL
	case IsPostgresURL(d.text):
		p.syntax = syntaxPostgresURL
	default:
		p.syntax = syntaxPostgresKeywords
	}

	if p.err = p.setShape(d.text, d.resolved); p.err != nil || p.prefix > 0 {
		return p, true
	}
	switch p.syntax {
	case syntaxPostgresURL:
		p.err = p.parsePostgresURL()
	case syntaxPostgresKeywords:
		p.err = p.parsePostgresKeywords()
	case syntaxURL:
		p.err = p.parseURL(urlGrammars[p.typ])
	case syntaxNone:
		// There's no grammar, so it returned above.
	}
	return p, true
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

// isPlaceholders returns true if s, which is part of a shape, is one or more
// placeholders, and nothing else.
func isPlaceholders(s string) bool {
	return s != "" && strings.Trim(s, "\x00") == ""
}
