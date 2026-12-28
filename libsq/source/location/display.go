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
			// The password of "h:5432?password=p@ss" is "5432?password=p". A "&" or
			// ";" can be typed instead of the "?".
			if i := strings.IndexAny(text, "?#"); i >= 0 && strings.Contains(text[i:], "=") ||
				strings.Contains(strings.ToLower(text), "password=") {
				return true
			}
		case partUser, partHost, partDatabase:
			// The user of "localhost?password=p@ss" is "localhost?password=p".
			if strings.Contains(text, "=") || p.hasLogin(pt) ||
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

// hasLateAt returns true if there's an "@" that doesn't end the userinfo of a URL, and
// what looks like the authority can be the start of a login. For that, there's a ":"
// before the "@", as in "alice:2024/Winter@h/d". Or, if there's no userinfo, the "/"
// can be typed for the ":", as in Oracle's "alice/hunter2@h".
func (p parsed) hasLateAt() bool {
	authority, rest := p.shape[p.authority.start:p.authority.end], p.shape[p.authority.end:]
	path, _, _ := strings.Cut(rest, "?")
	if p.userinfo {
		// An "@" in a param is ordinary.
		return strings.Contains(authority, ":") && containsAtSign(path) && !p.everyHost(isIPv6)
	}
	if colon := strings.IndexAny(authority, ":\x00"); colon >= 0 { // A placeholder can supply the ":".
		return containsAtSign(authority[colon:]+rest) && !p.everyHost(isIPv6)
	}
	// "%40" doesn't count, because the name of a database can have one.
	return authority != "" && strings.Contains(path, "@") && !p.everyHost(func(host string) bool {
		return isIPv6(host) || isPostgresSocket(host)
	})
}

// everyHost returns true if is returns true for every host of a URL's authority.
func (p parsed) everyHost(is func(host string) bool) bool {
	return !slices.ContainsFunc(p.parts, func(pt part) bool {
		return pt.kind == partHost && !is(p.value(pt))
	})
}

func isIPv6(host string) bool {
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Is6()
}

// value returns the value of pt as pgx reads it, with a placeholder's bytes as NUL.
func (p parsed) value(pt part) string {
	if p.url {
		value, _ := decodePostgres(p.shape, pt.span)
		return value
	}
	text := p.shape[pt.start:pt.end]
	if pt.quoted {
		text = text[1 : len(text)-1]
	}
	return unescapePostgres(text)
}

// hasLogin returns true if the value of pt has "://" in it, or a ":" with an "@"
// after it. In a param or field, a user or host with a password after it, such as
// "alice:hunter2", counts too. So does the user of a URL that has no password: in
// "alice%3Ahunter2@h", the ":" is encoded. If the URL has a password, the ":" can be
// in the user's name, as in Amazon Redshift's "IAM:alice".
func (p parsed) hasLogin(pt part) bool {
	value := p.value(pt)
	_, after, colon := strings.Cut(value, ":")
	if strings.Contains(after, "@") || strings.Contains(value, "://") {
		return true
	}
	if pt.kind == partUser {
		return colon && !p.hasURLPassword()
	}
	switch strings.ToLower(pt.key) {
	case "user":
		return colon
	case "host":
		return slices.ContainsFunc(strings.Split(value, ","), hasPassword)
	default:
		return false
	}
}

// hasURLPassword returns true if there's a password before the "@" of a URL, and it
// isn't empty.
func (p parsed) hasURLPassword() bool {
	return slices.ContainsFunc(p.parts, func(pt part) bool {
		return pt.kind == partPassword && p.value(pt) != ""
	})
}

// hasPassword returns true if host has a ":" in it that isn't before a port, or in
// an IPv6 address or the path of a socket. An empty port doesn't count, because the
// host can be from a list: in "u:,hunter2", the password starts with the comma.
func hasPassword(host string) bool {
	if isPostgresSocket(host) {
		return false
	}
	addr, after, _ := strings.Cut(strings.TrimPrefix(host, "["), "]")
	if isIPv6(addr) && (after == "" || after[0] == ':') {
		host = after
	}
	_, port, ok := strings.Cut(host, ":")
	return ok && (port == "" || strings.Trim(port, "0123456789") != "" && !isPlaceholders(port))
}

// ambiguous returns true if sq can't tell which part of the location is the
// password, or if there's more than a user, host or database in the param or field
// for it. pgx quotes those three when it can't connect. In a keyword string, a "=" in
// any other safe field counts too, because its value can have other fields in it.
// Elsewhere it can be ordinary, as in "options='-c search_path=x'", or in
// "?application_name=a%3Db".
func (p parsed) ambiguous() bool {
	if p.masked() || p.hasTail() {
		return true
	}
	return slices.ContainsFunc(p.parts, func(pt part) bool {
		switch pt.key {
		case "user", "host", "database":
			return p.hasMore(pt)
		default:
			return !p.url && p.hasFields(pt) && ClassifyParam(drivertype.Pg, pt.key) == ParamSafe
		}
	})
}

// hasTail returns true if there's text after the placeholders that the location
// starts with.
func (p parsed) hasTail() bool {
	return p.prefix > 0 && p.prefix < len(p.shape)
}

// hasMore returns true if the value of a param or field can have more in it than
// its name says: a login, or other fields.
func (p parsed) hasMore(pt part) bool {
	return p.hasLogin(pt) || p.hasFields(pt)
}

// hasFields returns true if the value of a param or field has a "=" in it, because
// then it can have other fields in it. For example, pgx reads all of
// "host=h;password=p" as the host. In a URL, the "=" is typed as "%3D".
func (p parsed) hasFields(pt part) bool {
	return strings.Contains(p.value(pt), "=")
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
