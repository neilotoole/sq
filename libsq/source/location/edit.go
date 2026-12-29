package location

import (
	"net/url"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/secret"
)

// This file changes parts of a location. The rest of the text stays as it is.

// paramEscaper turns the result of url.QueryEscape into the value of a Postgres
// param. pgx reads "+" as itself, and "$" doesn't have to be encoded.
var paramEscaper = strings.NewReplacer("+", "%20", "%24", "$")

// WithDatabase returns a copy of l, a URL, that names database name. Any param
// that names a database is unchanged. It returns an error if l isn't a URL, doesn't
// parse, or has a placeholder, or if there's no grammar for its driver.
func (l Loc) WithDatabase(name string) (Loc, error) {
	p, err := l.parseForEdit()
	if err != nil {
		return Loc{}, err
	}

	text := l.data().text
	path := p.path()
	return l.WithText(text[:path.start] + "/" + l.escapeDollar(url.PathEscape(name)) + text[path.end:]), nil
}

// EditParams returns a copy of l, a URL, with its params changed. It calls edit
// with the decoded name and value of each. If edit returns false, the param is
// removed. A param whose value edit doesn't change keeps its text. Then add is
// appended, each as "name=value", already encoded. If l has no database, there's
// a "/" before the params, so that an "@" in one isn't read as the end of the
// userinfo. The errors are as for WithDatabase.
//
// The value passed to edit can be a secret.
func (l Loc) EditParams(edit func(key, value string) (string, bool), add ...string) (Loc, error) {
	p, err := l.parseForEdit()
	if err != nil {
		return Loc{}, err
	}

	text := l.data().text
	var params []string
	for _, pt := range p.parts {
		if pt.kind != partParam {
			continue
		}
		key := l.decodeForEdit(span{pt.whole.start, pt.start - len("=")})
		value := l.decodeForEdit(pt.span)
		edited, keep := edit(key, value)
		if !keep {
			continue
		}
		param := text[pt.whole.start:pt.whole.end]
		if edited != value {
			param = text[pt.whole.start:pt.start] + l.escapeDollar(paramEscaper.Replace(url.QueryEscape(edited)))
		}
		params = append(params, param)
	}
	params = append(params, add...)

	path := p.path()
	text = text[:path.end]
	if len(params) > 0 {
		if path.start == path.end {
			text += "/"
		}
		text += "?" + strings.Join(params, "&")
	}
	return l.WithText(text), nil
}

// WithoutLogin returns a copy of l without the user and password before its host. It returns l if
// that's not a URL, or doesn't parse. Its params can still have a secret.
func (l Loc) WithoutLogin() Loc {
	d := l.data()
	p, ok := d.parse()
	if !ok || p.err != nil || !p.userinfo {
		return l
	}
	at := strings.LastIndexByte(p.shape[p.authority.start:p.authority.end], '@')
	return l.WithText(d.text[:p.authority.start] + d.text[p.authority.start+at+1:])
}

// parseForEdit returns the parts of l, or an error if l can't be edited. The error
// doesn't quote l.
func (l Loc) parseForEdit() (parsed, error) {
	p, ok := l.data().parse()
	switch {
	case !ok || p.syntax != syntaxPostgresURL:
		return parsed{}, errz.New("can't change location: not a Postgres URL")
	case len(p.refs) > 0:
		return parsed{}, errz.New("can't change location: it has a placeholder")
	default:
		return p, l.Err()
	}
}

// path returns the span of a URL's database, including the "/" before it. It's
// empty if there's no "/".
func (p parsed) path() span {
	path := span{p.authority.end, p.authority.end}
	for _, pt := range p.parts {
		if pt.kind == partDatabase {
			path.end = pt.end
		}
	}
	return path
}

// decodeForEdit returns the value of the text of l at sp, as pgx reads it once l is
// resolved. So "$$" is unescaped first: "%24%24" stands for "$$", not "$".
func (l Loc) decodeForEdit(sp span) string {
	d := l.data()
	text := d.text[sp.start:sp.end]
	if !d.resolved {
		text = secret.Unescape(text)
	}
	value, _ := decodePostgres(text, span{0, len(text)})
	return value
}

// escapeDollar returns s as l's text needs it: in a template, "$$" stands for "$".
func (l Loc) escapeDollar(s string) string {
	if l.Resolved() {
		return s
	}
	return secret.Escape(s)
}
