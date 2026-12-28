package location

import (
	"strings"

	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// span is a range of byte offsets in a location's text.
type span struct{ start, end int }

// partKind is the kind of a part of a location.
type partKind uint8

const (
	partUser partKind = iota
	partPassword
	partHost
	partPort
	partDatabase
	partParam // a URL's param, or a field of a keyword string
)

// part is a part of a location. It can be empty, as the password is in
// "postgres://alice:@h". A URL always has a host. It has any other part only if
// it has the delimiter before or, for the user, after it.
type part struct {
	key    string // for a param or field, its decoded name, with "dbname" as "database"
	span          // for a param or field, its value, including any quotes
	whole  span   // for a param or field, all of it, including its name
	kind   partKind
	quoted bool // the value is in single quotes
}

// parsed is a location's text, split into parts. If err is set, the rest can be
// incomplete.
type parsed struct {
	err       *syntaxError
	shape     string // the text, with each byte of a placeholder as NUL
	refs      []span // the placeholders
	parts     []part // in order, without any placeholder that's a whole param or field
	authority span   // a URL's userinfo and hosts
	prefix    int    // the end of the placeholders that the text starts with, or 0
	url       bool   // a URL, not a keyword string
	userinfo  bool   // a URL that has an "@" before any "/"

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

// parse splits d's text into parts, in the same way as the library that connects
// to it. It returns false if there's no grammar for d.
//
// If the text starts with a placeholder, nothing after it is parsed, because the
// placeholder can supply anything, including the scheme.
func (d locData) parse() (parsed, bool) {
	p := parsed{
		url: strings.HasPrefix(d.text, "postgres://") || strings.HasPrefix(d.text, "postgresql://"),
	}
	if d.typ != drivertype.Pg && (d.typ != drivertype.None || !p.url) {
		return parsed{}, false
	}

	if p.err = p.setShape(d.text, d.resolved); p.err != nil || p.prefix > 0 {
		return p, true
	}
	if p.url {
		p.err = p.parsePostgresURL()
	} else {
		p.err = p.parsePostgresKeywords()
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

// isPlaceholders returns true if s, which is part of a shape, is one or more
// placeholders, and nothing else.
func isPlaceholders(s string) bool {
	return s != "" && strings.Trim(s, "\x00") == ""
}
