package location

import (
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// This file reads the URL of a driver that parses it with net/url, or whose library does, and the
// HTTP URL of a file. A library can have a copy of net/url, as ClickHouse's does. See parse,
// parseAuthority and parseQuery in net/url's url.go.

// urlRules is how a driver's URLs differ from the others.
type urlRules struct {
	scheme     string // the only scheme, or "" for any
	hostList   bool   // the hosts are a list, separated by commas
	needsPort  bool
	bareIPv6   bool // the host can be an IPv6 address without brackets: see isBareIPv6
	needsHost  bool // no host can be empty
	noFragment bool // a "#" with text after it is an error
	anyCase    bool // the scheme can have upper-case letters
	semicolons bool // a ";" in a param is ordinary, but net/url drops the param
	rawPath    bool // a "%" in the path or fragment is ordinary
}

// urlGrammars has the rules for each driver whose locations are read by parseURL.
var urlGrammars = map[drivertype.Type]urlRules{ //nolint:exhaustive
	drivertype.MSSQL:      {scheme: "sqlserver", bareIPv6: true},
	drivertype.MySQL:      {scheme: "mysql", bareIPv6: true},
	drivertype.ClickHouse: {hostList: true},
	drivertype.Oracle:     {needsPort: true},
	drivertype.Rqlite:     {scheme: "rqlite", needsHost: true},
	drivertype.Cassandra: {
		scheme: "cassandra", anyCase: true, hostList: true, needsHost: true, noFragment: true,
	},
	drivertype.Databricks: {
		scheme: "databricks", needsPort: true, needsHost: true, noFragment: true, semicolons: true,
	},
}

// hasScheme returns true if text starts with scheme and "://". If anyCase is true, the letters
// can be in upper or lower case.
func hasScheme(text, scheme string, anyCase bool) bool {
	typed, _, ok := strings.Cut(text, "://")
	return ok && (typed == scheme || anyCase && strings.EqualFold(typed, scheme))
}

// urlStart matches the start of a URL, up to its authority. For a driver that takes any
// scheme, the library also accepts a URL that has none, such as "//alice@h:9000/d".
var urlStart = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9+.-]*:)?//`)

// ipv6Template matches the shape of an IPv6 address in brackets that has a placeholder. Its
// zone, which starts at the "%25", can have any character.
var ipv6Template = regexp.MustCompile(`^\[[\x00:.[:xdigit:]]*(?:%25.*)?\]$`)

// problemHost is why net/url rejects a host for a reason other than its brackets or port.
const problemHost = "invalid host"

// parseURL sets the parts of p, whose shape is a URL, as net/url reads it.
//
// It rejects some hosts and ports that net/url accepts, because no library can connect with
// them, and the usual reason for one is that part of the password is there.
func (p *parsed) parseURL(rules urlRules) *syntaxError {
	s := p.shape
	start := len(urlStart.FindString(s))
	switch {
	case rules.scheme != "" && !hasScheme(s, rules.scheme, rules.anyCase):
		return &syntaxError{"doesn't start with '" + rules.scheme + "://'", -1}
	case start == 0:
		return &syntaxError{"no '://' after the scheme", -1}
	}

	// Each delimiter is looked for only in what's before the one that was found last. So in
	// "h#a?b", the "?" is part of the fragment.
	hash := indexFrom(s, start, "#")
	question := indexFrom(s[:hash], start, "?")
	slash := indexFrom(s[:question], start, "/")
	p.authority = span{start, slash}
	at := strings.LastIndexByte(s[:slash], '@') // There's none before the authority.
	p.userinfo = at >= 0

	login := span{start, max(at, start)}
	path := span{min(slash+1, question), question}
	fragment := span{min(hash+1, len(s)), len(s)}
	// net/url doesn't check the fragment for control characters. NUL is part of a placeholder.
	if i := strings.IndexFunc(s[:hash], func(r rune) bool { return r > 0 && r < ' ' || r == 0x7f }); i >= 0 {
		return &syntaxError{"control character isn't allowed", i}
	}
	if i := strings.IndexFunc(s[login.start:login.end], isNotLoginRune); i >= 0 {
		return &syntaxError{"character must be percent-encoded", login.start + i}
	}
	encoded := []span{login, path, fragment}
	if rules.rawPath {
		encoded = encoded[:1]
	}
	for _, sp := range encoded {
		if _, err := decodeURL(s, sp, false); err != nil {
			return err
		}
	}

	if p.userinfo {
		user := span{login.start, indexFrom(s[:login.end], login.start, ":")}
		p.parts = append(p.parts, part{kind: partUser, span: user})
		if user.end < login.end {
			p.parts = append(p.parts, part{kind: partPassword, span: span{user.end + 1, login.end}})
		}
	}
	for i := max(at+1, start); i <= slash; {
		host := span{i, slash}
		if rules.hostList {
			host.end = indexFrom(s[:slash], i, ",")
		}
		if text := s[host.start:host.end]; rules.bareIPv6 && isBareIPv6(p.typ, text) {
			// The driver takes all of it for the host, even if the end looks like a port.
			p.bareIPv6 = true
			p.parts = append(p.parts, part{kind: partHost, span: host})
		} else if err := p.addURLHost(host, rules); err != nil {
			return err
		}
		i = host.end + 1
	}
	if slash < question {
		kind := partDatabase
		if p.syntax == syntaxHTTP {
			kind = partPath
		}
		p.parts = append(p.parts, part{kind: kind, span: path})
	}
	for i := question + 1; i < hash; {
		param := span{i, indexFrom(s[:hash], i, "&")}
		p.addURLParam(param, rules)
		i = param.end + 1
	}
	if rules.noFragment && fragment.start < fragment.end {
		return &syntaxError{"fragment isn't allowed", hash}
	}
	if hash < len(s) {
		p.parts = append(p.parts, part{kind: partFragment, span: fragment})
	}
	return nil
}

// isNotLoginRune returns true if net/url rejects r in the user or password of a URL. NUL is
// part of a placeholder.
func isNotLoginRune(r rune) bool {
	isAlphanumeric := r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
	return !isAlphanumeric && !strings.ContainsRune("\x00-._:~!$&'()*+,;=%@", r)
}

// addURLHost adds the host that's at sp, and its port if it has one.
func (p *parsed) addURLHost(sp span, rules urlRules) *syntaxError {
	s := p.shape[:sp.end]
	colon := indexFrom(s, sp.start, ":")
	if open := indexFrom(s, sp.start, "["); open < sp.end {
		// The zone of an IPv6 address can have a "]" in it.
		end := strings.LastIndexByte(s, ']')
		if end < open {
			return &syntaxError{problemIPv6, open}
		}
		if colon = end + 1; colon < sp.end && s[colon] != ':' {
			return &syntaxError{problemIPv6, colon}
		}
	}

	port := span{min(colon+1, sp.end), sp.end}
	if _, err := strconv.ParseUint(s[port.start:], 10, 16); err != nil &&
		port.start < port.end && !slices.Contains(p.refs, port) {
		return &syntaxError{problemPort, port.start}
	}

	host := span{sp.start, colon}
	text := s[host.start:host.end]
	hasRef := strings.Contains(text, "\x00")
	inBrackets := strings.HasPrefix(text, "[")
	if inBrackets && hasRef {
		// The placeholder can supply any part of the address, so there's less to check.
		if end := strings.IndexByte(text, ']') + 1; end < len(text) {
			return &syntaxError{problemIPv6, host.start + end}
		}
		if !ipv6Template.MatchString(text) {
			return &syntaxError{problemHost, host.start}
		}
	} else if _, err := url.Parse("x://" + strings.ReplaceAll(text, "\x00", "0")); err != nil {
		return &syntaxError{problemHost, host.start}
	}
	if rules.needsHost && text == "" {
		return &syntaxError{"no host", host.start}
	}
	if rules.needsPort && colon == sp.end && !hasRef {
		return &syntaxError{"host has no port", host.start}
	}

	if inBrackets {
		host = span{host.start + 1, host.end - 1}
	}
	p.parts = append(p.parts, part{kind: partHost, span: host})
	if colon < sp.end {
		p.parts = append(p.parts, part{kind: partPort, span: port})
	}
	return nil
}

// addURLParam adds the param that's at sp, unless it's empty, or is only placeholders, which
// can supply any number of params.
func (p *parsed) addURLParam(sp span, rules urlRules) {
	s := p.shape[:sp.end]
	text := s[sp.start:]
	if text == "" || isPlaceholders(text) {
		return
	}

	eq := indexFrom(s, sp.start, "=")
	value := span{min(eq+1, sp.end), sp.end}
	name, badName := decodeURL(s, span{sp.start, eq}, true)
	_, badValue := decodeURL(s, value, true)
	if p.syntax == syntaxHTTP && strings.Trim(s[value.start:], "=") == "" {
		eq = sp.end // The name can be a token in base64, which can end with "=".
	}
	dropped := badName != nil || badValue != nil || strings.Contains(text, ";") && !rules.semicolons
	if eq < sp.end && !dropped {
		p.addField(name, value, sp, false)
		return
	}

	if dropped {
		name = "" // In "database=d;password=p", it isn't "database".
	}
	p.addBareField(name, sp)
}

// decodeURL returns the value of the part of a URL at sp. In a param, "+" is a space. Each
// byte of a placeholder is a NUL in it, as it is in shape.
func decodeURL(shape string, sp span, isParam bool) (string, *syntaxError) {
	var sb strings.Builder
	for i := sp.start; i < sp.end; i++ {
		switch {
		case shape[i] == '%':
			decoded, size := decodeEscape(shape[i:sp.end])
			if size == 0 {
				return "", &syntaxError{problemEscape, i}
			}
			sb.WriteString(decoded)
			i += size - 1
		case shape[i] == '+' && isParam:
			sb.WriteByte(' ')
		default:
			sb.WriteByte(shape[i])
		}
	}
	return sb.String(), nil
}

// decodeEscape returns the byte that's percent-encoded at the start of s, which starts with
// "%", and the number of bytes that it takes up in s. That's 0 if it isn't valid. If a
// placeholder supplies a digit, decoded is empty, and size is up to where it starts.
func decodeEscape(s string) (decoded string, size int) {
	digits := s[1:min(3, len(s))]
	if n := strings.IndexByte(digits, 0); n >= 0 && (n == 0 || isHexDigit(digits[0])) {
		return "", 1 + n
	}
	c, err := strconv.ParseUint(digits, 16, 8)
	if err != nil || len(digits) != 2 {
		return "", 0
	}
	return string([]byte{byte(c)}), 3
}

// isBareIPv6 returns true if host, which has no brackets, is an IPv6 address that the driver for typ
// can connect to. To net/url, the last group of the address is a port. For MySQL, that must be
// decimal digits, because sq adds the default port to the address if there's nothing after the last
// ":", as in "2001:db8::".
func isBareIPv6(typ drivertype.Type, host string) bool {
	if !isIPv6(host) || strings.Contains(host, "%") {
		return false
	}
	last := host[strings.LastIndexByte(host, ':')+1:]
	return typ != drivertype.MySQL || last != "" && strings.Trim(last, "0123456789") == ""
}
