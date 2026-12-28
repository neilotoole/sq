package location

import (
	"net/netip"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// This file has the rules for which parts of a location are shown. All output is
// the original text with some spans replaced.

// ParamClass says whether the value of a connection param can be shown.
type ParamClass uint8

const (
	ParamUnlisted ParamClass = iota // not known, so it's masked
	ParamSafe
	ParamSecret
)

// ClassifyParam returns the class of a param of driver typ. Case doesn't matter.
func ClassifyParam(typ drivertype.Type, key string) ParamClass {
	if typ != drivertype.Pg {
		return ParamUnlisted
	}
	return postgresParams[strings.ToLower(key)]
}

// masked returns true if the whole location is masked, because the text doesn't
// parse, or because part of the password could be in any part of it.
func (p parsed) masked() bool {
	if p.err != nil || p.hide {
		return true
	}
	for _, pt := range p.parts {
		text := p.shape[pt.start:pt.end]
		switch pt.kind {
		case partParam:
			if strings.ContainsFunc(pt.key, func(r rune) bool { return !isNameRune(r) }) {
				return true
			}
		case partPassword:
			// The password of "h:5432?password=p@ss" is "5432?password=p".
			if _, params, _ := strings.Cut(text, "?"); strings.Contains(params, "=") {
				return true
			}
		case partUser, partHost, partDatabase:
			// The user of "localhost?password=p@ss" is "localhost?password=p".
			if strings.Contains(text, "=") || p.hasLogin(pt.span) ||
				pt.kind == partUser && strings.Contains(text, "?") {
				return true
			}
		case partPort:
			// If it isn't a valid port, err or hide is set.
		}
	}
	return p.url && p.hasLateAt()
}

// isNameRune returns true if r can be in the name of a param. NUL is part of a
// placeholder.
func isNameRune(r rune) bool {
	return r == 0 || r == '_' || r == '.' || r == '-' ||
		r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
}

// hasLateAt returns true if there's a ":" in the authority of a URL, and an "@"
// after it that doesn't end the userinfo. Then what looks like a host and port can
// be the user and the start of the password, as in "alice:2024/Winter@h/d".
func (p parsed) hasLateAt() bool {
	authority, rest := p.shape[p.authority.start:p.authority.end], p.shape[p.authority.end:]
	if p.userinfo {
		if !strings.Contains(authority, ":") {
			return false
		}
		rest, _, _ = strings.Cut(rest, "?") // An "@" in a param is ordinary.
	} else {
		colon := strings.IndexAny(authority, ":\x00") // A placeholder can supply the ":".
		if colon < 0 {
			return false
		}
		rest = authority[colon:] + rest
	}
	return containsAtSign(rest) && slices.ContainsFunc(p.parts, func(pt part) bool {
		return pt.kind == partHost && !p.isIPv6(pt.span)
	})
}

// isIPv6 returns true if the host at sp is an IPv6 address.
func (p parsed) isIPv6(sp span) bool {
	host, _ := decodePostgres(p.shape, sp)
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Is6()
}

// hasLogin returns true if the text at sp has "://" in it, or a ":" with an "@"
// after it. In a URL, any of them can be percent-encoded.
func (p parsed) hasLogin(sp span) bool {
	text := p.shape[sp.start:sp.end]
	if p.url {
		text, _ = decodePostgres(p.shape, sp)
	}
	_, after, _ := strings.Cut(text, ":")
	return strings.Contains(after, "@") || strings.Contains(text, "://")
}

// ambiguous returns true if sq can't tell which part of the location is the
// password, or if a URL has a login in one of the params that pgx quotes when it
// can't connect: the user, host or database.
func (p parsed) ambiguous() bool {
	if p.masked() || p.hasTail() {
		return true
	}
	return slices.ContainsFunc(p.parts, func(pt part) bool {
		switch pt.key {
		case "user", "host", "database":
			return p.hasMore(pt)
		case "password":
			return false
		default:
			return !p.url && p.hasMore(pt)
		}
	})
}

// hasTail returns true if there's text after the placeholders that the location
// starts with.
func (p parsed) hasTail() bool {
	return p.prefix > 0 && p.prefix < len(p.shape)
}

// hasMore returns true if the value of a param or field can have more in it than
// its name says: a login, or, in a keyword string, other fields. For example, pgx
// reads all of "host=h;password=p" as the host.
func (p parsed) hasMore(pt part) bool {
	return p.hasLogin(pt.span) || !p.url && strings.Contains(p.shape[pt.start:pt.end], "=")
}

// secrets returns the text to mask, if the whole location isn't masked. Each is a
// URL's password, the end of its user, or the value of a param or field.
func (p parsed) secrets() []part {
	var secrets []part
	for _, pt := range p.parts {
		switch pt.kind {
		case partPassword:
			secrets = append(secrets, pt)
		case partUser:
			if pt.span = p.userTail(pt.span); pt.start < pt.end {
				secrets = append(secrets, pt)
			}
		case partParam:
			if p.isSecret(pt) {
				secrets = append(secrets, pt)
			}
		case partHost, partPort, partDatabase:
		}
	}
	return secrets
}

// userTail returns the part of a URL's user that's masked: if there's no password,
// it's what follows the first placeholder, which can supply the ":".
func (p parsed) userTail(user span) span {
	if len(p.refs) == 0 || p.refs[0].end > user.end || p.shape[user.end] == ':' {
		return span{user.end, user.end}
	}
	return span{p.refs[0].end, user.end}
}

// isSecret returns true if the value of a param or field is masked.
func (p parsed) isSecret(pt part) bool {
	sp := pt.span
	if p.url {
		sp = trimSpaces(p.shape, sp)
	} else if pt.quoted {
		sp = span{sp.start + 1, sp.end - 1}
	}
	value := p.shape[sp.start:sp.end]
	if strings.EqualFold(pt.key, "port") {
		return !p.isPortList(sp)
	}
	if value == "" || isPlaceholders(value) {
		return false
	}
	return ClassifyParam(drivertype.Pg, pt.key) != ParamSafe || p.hasMore(pt)
}

// isPortList returns true if the text at sp is a placeholder, or has only digits
// and commas.
func (p parsed) isPortList(sp span) bool {
	if slices.Contains(p.refs, sp) {
		return true
	}
	value := p.shape[sp.start:sp.end]
	if p.url {
		value, _ = decodePostgres(p.shape, sp)
	}
	return strings.Trim(value, "0123456789,") == ""
}

// display returns text, which p was parsed from, with its secrets masked.
func (p parsed) display(text string) string {
	const mask = "xxxxx"
	switch {
	case p.hasTail():
		return text[:p.prefix] + mask
	case !p.masked():
		var spans [][2]int
		for _, pt := range p.secrets() {
			spans = append(spans, [2]int{pt.start, pt.end})
		}
		return maskSpans(text, spans)
	case p.url:
		scheme, _, _ := strings.Cut(text, "://")
		return scheme + "://" + mask
	default:
		return mask
	}
}

// short returns a URL as "user@host:port/database", with each part as display
// shows it. If there's no user, there's no "@". For anything other than a URL, it
// returns the same as display.
func (p parsed) short(text string) string {
	if !p.url || p.masked() {
		return p.display(text)
	}

	var user string
	rest := p.authority
	for _, pt := range p.parts {
		switch pt.kind {
		case partUser:
			tail := p.userTail(pt.span)
			user = text[pt.start:tail.start]
			if tail.start < tail.end {
				user += "xxxxx"
			}
			rest.start = pt.end + 1 // Skip the "@".
		case partPassword:
			rest.start = pt.end + 1
		case partDatabase:
			rest.end = pt.end
		case partHost, partPort, partParam:
		}
	}
	if user != "" {
		user += "@"
	}
	return user + text[rest.start:rest.end]
}

// stripped returns text, which p was parsed from, without what display masks. It
// returns "" if display masks all of it, or all that follows a placeholder, or if
// it would mask all of the result.
func (p parsed) stripped(text string) string {
	if p.masked() || p.hasTail() {
		return ""
	}

	empty := ""
	if !p.url {
		empty = "''" // Without the quotes, the next field would become the value.
	}
	var spans [][2]int
	for _, pt := range p.secrets() {
		if pt.kind != partParam && isPlaceholders(p.shape[pt.start:pt.end]) {
			continue
		}
		if pt.kind == partPassword {
			pt.start-- // the ":"
		}
		spans = append(spans, [2]int{pt.start, pt.end})
	}
	text = replaceSpans(text, spans, empty)

	// If p has no placeholders, text is the same whether it's resolved or not.
	d := locData{typ: drivertype.Pg, text: text, resolved: len(p.refs) == 0}
	if again, _ := d.parse(); again.masked() {
		return ""
	}
	return text
}
