package location

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// This file moves the secrets in a location to a store, such as the OS keyring.

// MoveSecrets returns a copy of l in which each secret is replaced by a placeholder. For each, it
// calls store, which saves value and returns its placeholder, such as "${keyring:j2k7m3pxtz}". The
// rest of l, including a placeholder that's there already, is unchanged. If l has no secret,
// MoveSecrets returns l.
//
// A secret is anything that Display masks, except for a placeholder, an empty password, part of a
// file's path, such as "/data/10:30@home.csv", or an ordinary param of a file or its URL, such as
// "?schema=main" or "?page=2".
//
// The value of a URL's user or password is decoded, because secret.Registry.Expand encodes it. But
// if net/url can't parse the URL, as in "postgres://alice:p%40ss@h1:5432,h2/d", Expand can't tell
// that, and value is as it's typed. So is any other value, which doesn't include the quotes around it.
//
// It returns an error, which doesn't quote l, if l doesn't parse, if Display masks all of l, because
// any of it could then be the secret, or if the driver would read the result differently from l. In
// those cases, store isn't called. If store returns an error, so does MoveSecrets.
func (l Loc) MoveSecrets(store func(value string) (placeholder string, err error)) (Loc, error) {
	d := l.data()
	if d.resolved {
		return Loc{}, errz.New("can't move the secrets of a resolved location")
	}
	d.typ = d.moveType()
	p, _ := d.parse()
	secrets, err := p.secretsToMove(d.text)
	if err != nil || len(secrets) == 0 {
		return l, err
	}

	// Expand encodes the value of a placeholder only if it's in the userinfo of what net/url reads
	// as a URL.
	for _, decode := range []bool{true, false} {
		values := make([]string, len(secrets))
		for i, pt := range secrets {
			values[i] = p.valueToMove(d.text, pt, decode)
		}
		if !d.canMove(p, secrets, values) {
			continue
		}

		var sb strings.Builder
		pos := 0
		for i, pt := range secrets {
			placeholder, err := store(values[i])
			if err != nil {
				return l, err
			}
			sb.WriteString(d.text[pos:pt.start])
			sb.WriteString(placeholder)
			pos = pt.end
		}
		sb.WriteString(d.text[pos:])
		return l.WithText(sb.String()), nil
	}
	return l, errz.New("the location would be read differently with a placeholder for its secret")
}

// moveType returns the driver whose grammar says which parts of d are secrets. A driver that the
// user defines reads documents. If there's no type, text with no scheme could be the path of a
// database, which can have params.
func (d locData) moveType() drivertype.Type {
	switch {
	case d.typ != drivertype.None && !IsServer(d.typ) && !isFileDB(d.typ):
		return drivertype.CSV
	case d.typ == drivertype.None && d.grammarType() == drivertype.None && !d.isFileURL():
		return drivertype.SQLite
	default:
		return d.typ
	}
}

const cantTell = "can't tell if the location has a secret, or which part it is"

// secretsToMove returns the parts of text, which q was parsed from, that MoveSecrets replaces. None
// has a placeholder in it. It returns an error if it can't tell.
func (q parsed) secretsToMove(text string) ([]part, error) {
	p := q
	isFile := p.syntax == syntaxFile
	var tail, shift int // The start of the text in p, and what to add to an offset in p.
	if p.err == nil && p.prefix > 0 {
		if isFile {
			p.prefix = 0
			p.err = p.parseFile() // Display masks the params too, so they aren't in p yet.
		} else if p.hasTail() {
			// The placeholder can have anything in it, so try the start of a location.
			start := p.prefixStandIn()
			tail, shift = len(start), p.prefix-len(start)
			d := locData{typ: p.typ, text: start + text[p.prefix:]}
			p, _ = d.parse()
		}
	}
	if p.err != nil {
		return nil, p.invalid()
	}
	masked := p.masked()
	if !isFile && masked {
		return nil, errz.New(cantTell)
	}

	var secrets []part
	for _, pt := range p.secrets() {
		if !p.isMoved(pt) {
			continue
		}
		if pt.quoted {
			pt.start++
			pt.end--
		}
		pt.start = max(pt.start, tail)
		for _, ref := range append(slices.Clone(p.refs), span{pt.end, pt.end}) {
			if ref.end < pt.start || ref.start > pt.end || pt.start >= pt.end {
				continue
			}
			if literal := pt; ref.start > pt.start {
				literal.span = span{pt.start + shift, ref.start + shift}
				secrets = append(secrets, literal)
			}
			pt.start = ref.end
		}
	}
	if masked && len(secrets) > 0 {
		return nil, errz.New(cantTell) // There can be another in the path of the file.
	}
	return secrets, nil
}

// isMoved returns true if MoveSecrets replaces pt, which Display masks.
func (p parsed) isMoved(pt part) bool {
	isFile := p.syntax == syntaxFile || p.syntax == syntaxHTTP
	switch pt.kind { //nolint:exhaustive
	case partPath:
		return false
	case partParam:
		return !isFile || p.isSecretFileParam(pt)
	case partUser:
		// Otherwise, it's masked only in case a placeholder has the ":" before a password. In the URL of
		// a file, it isn't a token if the password is a placeholder.
		return p.isTokenUser(pt.span) && !(isFile && p.hasPlaceholderPassword())
	default:
		return true
	}
}

// hasPlaceholderPassword returns true if the password of a URL is only placeholders.
func (p parsed) hasPlaceholderPassword() bool {
	return slices.ContainsFunc(p.parts, func(pt part) bool {
		return pt.kind == partPassword && isPlaceholders(p.shape[pt.start:pt.end])
	})
}

// prefixStandIn returns a value for the placeholders that the location of a server starts with: the
// start of a URL, or of a keyword string if what follows them continues one.
func (p parsed) prefixStandIn() string {
	tail := p.shape[p.prefix:]
	next := tail[0]
	switch {
	case p.typ == drivertype.Pg && strings.IndexByte(pgSpace, next) >= 0:
		return "host=h"
	case p.typ == drivertype.MSSQL && next == ';':
		return "server=h"
	}

	start := string(p.typ) + "://h"
	if urlGrammars[p.typ].needsPort && strings.IndexByte("/?#&", next) >= 0 {
		start += ":1"
	}
	if path, _, _ := strings.Cut(tail, "?"); p.typ == drivertype.BigQuery && !strings.Contains(path, "/") {
		start += "/d"
	}
	if next == '&' { // The URL has params already.
		start += "?a=1"
	}
	return start
}

// valueToMove returns the value to store for pt, a secret in text, which p was parsed from. If
// decode is true, the user or password of a URL is decoded.
func (p parsed) valueToMove(text string, pt part, decode bool) string {
	value := secret.Unescape(text[pt.start:pt.end])
	isLogin := pt.kind == partUser || pt.kind == partPassword
	if !decode || !isLogin || !p.isURL() && p.prefix == 0 {
		return value
	}
	decoded, err := decodeURL(value, span{0, len(value)}, false)
	if err != nil {
		return value // The end of a "%40" is in a placeholder.
	}
	return decoded
}

// canMove returns true if the driver reads d, which p was parsed from, in the same way when each of
// secrets is replaced by a placeholder for the value at the same index, and no secret is left.
func (d locData) canMove(p parsed, secrets []part, values []string) bool {
	// Replace each placeholder with one that has a stand-in for its value.
	standIns := make(standInResolver, len(p.refs)+len(values))
	render := func(secrets []part) string {
		var sb strings.Builder
		pos := 0
		write := func(sp span, name, value string) {
			standIns[name] = value
			sb.WriteString(d.text[pos:sp.start] + "${" + standInScheme + ":" + name + "}")
			pos = sp.end
		}
		next := 0
		writeSecrets := func(end int) {
			for ; next < len(secrets) && secrets[next].start < end; next++ {
				write(secrets[next].span, "secret"+strconv.Itoa(next), values[next])
			}
		}
		for i, ref := range p.refs {
			writeSecrets(ref.start)
			value := "1" // It can be a port.
			switch {
			case p.prefix == 0 || p.syntax == syntaxFile || ref.end > p.prefix:
			case ref.start == 0:
				value = p.prefixStandIn()
			default:
				value = ""
			}
			write(ref, "ref"+strconv.Itoa(i), value)
		}
		writeSecrets(len(d.text) + 1)
		return sb.String() + d.text[pos:]
	}

	before, after := render(nil), render(secrets)
	moved := locData{typ: d.typ, text: after}
	movedParts, _ := moved.parse()
	if left, err := movedParts.secretsToMove(after); err != nil || len(left) > 0 {
		return false
	}

	was, wasOK := d.resolveStandIns(standIns, before)
	now, nowOK := d.resolveStandIns(standIns, after)
	return wasOK && nowOK && sameParts(was, now)
}

// resolveStandIns returns template with its placeholders resolved, as driver.ResolveSourceSecrets
// returns it to connect to d. It returns false if that would give an error.
func (d locData) resolveStandIns(standIns standInResolver, template string) (locData, bool) {
	reg := secret.NewRegistry()
	reg.Register(standInScheme, standIns)
	text, err := reg.Expand(context.Background(), template)
	if err != nil {
		return locData{}, false
	}
	if text != template { // If there's nothing to resolve, the location isn't munged.
		if text, err = MungeForDriver(d.typ, text); err != nil {
			return locData{}, false
		}
	}
	return locData{typ: d.typ, text: text, resolved: true}, true
}

// sameParts returns true if a and b, which are resolved, have the same parts with the same values.
func sameParts(a, b locData) bool {
	if a.text == b.text {
		return true
	}
	pa, _ := a.parse()
	pb, _ := b.parse()
	return pa.err == nil && pb.err == nil && slices.EqualFunc(pa.parts, pb.parts, func(x, y part) bool {
		return x.kind == y.kind && x.key == y.key && x.bare == y.bare && pa.value(x) == pb.value(y)
	})
}

// standInScheme is the scheme of the placeholders that canMove uses.
const standInScheme = "standin"

// standInResolver has a value for each placeholder that canMove uses.
type standInResolver map[string]string

// Resolve implements secret.Resolver.
func (r standInResolver) Resolve(_ context.Context, path string) (string, error) {
	return r[path], nil
}
