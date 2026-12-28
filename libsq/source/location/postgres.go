package location

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// This file reads a Postgres location as pgx v5 does. For a URL, see
// parseURLSettings in pgx's pgconn/parse_url.go, and for a keyword string,
// parseKeywordValueSettings in pgconn/config.go.

const (
	problemEscape = "invalid percent-encoding"
	problemIPv6   = "invalid IPv6 host"
	problemPort   = "invalid port"
)

// postgresParams holds the class of each known param, by its name in lower case.
// Param "options" isn't here, because it can set anything.
var postgresParams = map[string]ParamClass{
	"password":    ParamSecret,
	"sslpassword": ParamSecret,

	"user":                                ParamSafe,
	"host":                                ParamSafe,
	"hostaddr":                            ParamSafe,
	"port":                                ParamSafe,
	"dbname":                              ParamSafe,
	"database":                            ParamSafe,
	"application_name":                    ParamSafe,
	"fallback_application_name":           ParamSafe,
	"channel_binding":                     ParamSafe,
	"client_encoding":                     ParamSafe,
	"connect_timeout":                     ParamSafe,
	"datestyle":                           ParamSafe,
	"default_query_exec_mode":             ParamSafe,
	"description_cache_capacity":          ParamSafe,
	"gssencmode":                          ParamSafe,
	"idle_in_transaction_session_timeout": ParamSafe,
	"krbspn":                              ParamSafe,
	"krbsrvname":                          ParamSafe,
	"lock_timeout":                        ParamSafe,
	"max_protocol_version":                ParamSafe,
	"min_protocol_version":                ParamSafe,
	"passfile":                            ParamSafe,
	"pool_health_check_period":            ParamSafe,
	"pool_max_conn_idle_time":             ParamSafe,
	"pool_max_conn_lifetime":              ParamSafe,
	"pool_max_conn_lifetime_jitter":       ParamSafe,
	"pool_max_conns":                      ParamSafe,
	"pool_min_conns":                      ParamSafe,
	"pool_min_idle_conns":                 ParamSafe,
	"pool_ping_timeout":                   ParamSafe,
	"require_auth":                        ParamSafe,
	"search_path":                         ParamSafe,
	"service":                             ParamSafe,
	"servicefile":                         ParamSafe,
	"ssl":                                 ParamSafe,
	"sslcert":                             ParamSafe,
	"sslcertmode":                         ParamSafe,
	"sslkey":                              ParamSafe,
	"sslmode":                             ParamSafe,
	"sslnegotiation":                      ParamSafe,
	"sslrootcert":                         ParamSafe,
	"sslsni":                              ParamSafe,
	"statement_cache_capacity":            ParamSafe,
	"statement_timeout":                   ParamSafe,
	"target_session_attrs":                ParamSafe,
	"timezone":                            ParamSafe,
}

// IsPostgresURL returns true if pgx reads text as a URL, not as a keyword string. It
// doesn't look for "://", because "host=h dbname=postgres://x" is a keyword string.
func IsPostgresURL(text string) bool {
	return strings.HasPrefix(text, "postgres://") || strings.HasPrefix(text, "postgresql://")
}

// parsePostgresURL sets the parts of p, whose shape is a URL.
func (p *parsed) parsePostgresURL() *syntaxError {
	s := p.shape
	i := strings.Index(s, "://") + len("://")
	p.authority = span{i, i}

	// Only a "/" stops the search for the "@", so a "?" or "#" can be part of the
	// userinfo.
	if at := indexFrom(s, i, "@/"); at < len(s) && s[at] == '@' {
		p.userinfo = true
		user := span{i, indexFrom(s[:at], i, ":")}
		if err := p.addPostgresPart(partUser, user); err != nil {
			return err
		}
		if user.end < at {
			if err := p.addPostgresPart(partPassword, span{user.end + 1, at}); err != nil {
				return err
			}
		}
		i = at + 1
	}

	// There's a port for each host, which is empty if the host has none.
	var hosts, ports []span
	for {
		host := span{i, indexFrom(s, i, ":/?,")}
		i = host.end
		if strings.HasPrefix(s[host.start:], "[") {
			host.start++
			host.end = indexFrom(s, host.start, "]")
			if host.end == host.start || host.end == len(s) {
				return &syntaxError{problemIPv6, host.start - 1}
			}
			i = host.end + 1
			if i < len(s) && strings.IndexByte(":/?,", s[i]) < 0 {
				return &syntaxError{problemIPv6, i}
			}
		}
		hosts = append(hosts, host)
		p.parts = append(p.parts, part{kind: partHost, span: host})

		port := span{i, i}
		if i < len(s) && s[i] == ':' {
			port = span{i + 1, indexFrom(s, i+1, "/?,")}
			i = port.end
			p.parts = append(p.parts, part{kind: partPort, span: port})
		}
		ports = append(ports, port)

		if i == len(s) || s[i] != ',' {
			break
		}
		i++
	}
	p.authority.end = i
	hostList, err := decodePostgresList(s, hosts)
	if err != nil {
		return err
	}
	if _, err = decodePostgresList(s, ports); err != nil {
		return err
	}

	if i < len(s) && s[i] == '/' {
		db := span{i + 1, indexFrom(s, i+1, "?")}
		if err = p.addPostgresPart(partDatabase, db); err != nil {
			return err
		}
		i = db.end
	}

	if err = p.addPostgresParams(i + 1); err != nil {
		return err
	}
	if err = p.checkPostgresHosts(hosts[0].start, hostList); err != nil {
		return err
	}
	return p.checkPostgresPorts(ports)
}

// addPostgresPart adds the part of a URL at sp, or returns an error if it can't be
// decoded.
func (p *parsed) addPostgresPart(kind partKind, sp span) *syntaxError {
	p.parts = append(p.parts, part{kind: kind, span: sp})
	_, err := decodePostgres(p.shape, sp)
	return err
}

// addPostgresParams adds the params of a URL, which start at offset i.
func (p *parsed) addPostgresParams(i int) *syntaxError {
	s := p.shape
	for i < len(s) {
		whole := span{i, indexFrom(s, i, "&")}
		i = whole.end + 1
		text := s[whole.start:whole.end]
		if isPlaceholders(text) {
			continue // It can supply any number of params.
		}
		if strings.Count(text, "=") != 1 {
			return &syntaxError{"param must have one '='", whole.start}
		}

		eq := whole.start + strings.IndexByte(text, '=')
		key, err := decodePostgres(s, span{whole.start, eq})
		if err != nil {
			return err
		}
		value := span{eq + 1, whole.end}
		if _, err = decodePostgres(s, value); err != nil {
			return err
		}
		p.addPostgresField(key, value, whole, false)
	}
	return nil
}

// addPostgresField adds a param of a URL, or a field of a keyword string.
func (p *parsed) addPostgresField(key string, value, whole span, quoted bool) {
	if key == "dbname" {
		key = "database"
	}
	p.parts = append(p.parts, part{kind: partParam, span: value, key: key, whole: whole, quoted: quoted})
}

// lastParam returns the last param named key, which is the one that counts.
func (p *parsed) lastParam(key string) (part, bool) {
	for _, pt := range slices.Backward(p.parts) {
		if pt.kind == partParam && pt.key == key {
			return pt, true
		}
	}
	return part{}, false
}

// checkPostgresHosts returns an error if every host that pgx uses has an "@". pgx
// accepts that, but it means that the password has an "@" which isn't encoded, so
// the rest of the password is in the host. Arg list is the decoded hosts of the
// authority, and start is the offset of the first.
//
// It's not an error in the path of a socket, which can have an "@". But if that
// isn't encoded, it can also be the one that ends the password: the password of
// "alice:p@%2Fab@localhost" can be "p@/ab". So p.hide is set.
func (p *parsed) checkPostgresHosts(start int, list string) *syntaxError {
	some, all := hostsWithAt(list)
	p.hide = some || strings.Contains(p.shape[start:p.authority.end], "@")
	param, ok := p.lastParam("host")
	if !ok {
		if all {
			// The "@" to encode can be the one before the host, so say where that starts.
			return &syntaxError{"'@' in host: write it as %40 in a password", start}
		}
		return nil
	}

	// The param replaces the hosts of the authority. Without an "@" that isn't encoded,
	// it isn't checked. With one, its decoded hosts are checked in the same way as the
	// authority's, where "%40" counts as an "@" too, as the wrong one can be encoded.
	i := strings.IndexByte(p.shape[param.start:param.end], '@')
	if i < 0 {
		return nil
	}
	list, _ = decodePostgres(p.shape, param.span)
	some, all = hostsWithAt(list)
	if all {
		return &syntaxError{"'@' in host", param.start + i}
	}
	p.hide = p.hide || some
	return nil
}

// hostsWithAt returns whether some, and all, of the hosts in a decoded list have
// an "@". One in a socket path doesn't count.
func hostsWithAt(list string) (some, all bool) {
	all = true
	for host := range strings.SplitSeq(list, ",") {
		if strings.Contains(host, "@") && !isPostgresSocket(host) {
			some = true
		} else {
			all = false
		}
	}
	return some, all
}

// isPostgresSocket returns true if pgx reads host as the directory of a socket. On
// every OS, that includes a Windows path.
func isPostgresSocket(host string) bool {
	return strings.HasPrefix(host, "/") ||
		len(host) > 2 && host[0] >= 'A' && host[0] <= 'Z' && host[1:3] == `:\`
}

// checkPostgresPorts returns an error if a port that pgx uses isn't valid. Arg
// ports is the ports of the authority, which a param replaces.
func (p *parsed) checkPostgresPorts(ports []span) *syntaxError {
	i := slices.IndexFunc(ports, func(sp span) bool { return !p.isPostgresPort(sp) })
	if param, ok := p.lastParam("port"); ok {
		if !p.isPostgresPort(param.span) {
			return &syntaxError{problemPort, param.start}
		}
		p.hide = p.hide || i >= 0
		return nil
	}

	if i >= 0 {
		return &syntaxError{problemPort, ports[i].start}
	}
	return nil
}

// isPostgresPort returns true if the text at sp is a placeholder, or a list of
// ports, any of which can be empty.
func (p *parsed) isPostgresPort(sp span) bool {
	if slices.Contains(p.refs, trimSpaces(p.shape, sp)) {
		return true
	}
	list, err := decodePostgres(p.shape, sp)
	if err != nil {
		return false
	}
	for port := range strings.SplitSeq(list, ",") {
		if n, err := strconv.ParseUint(port, 10, 16); port != "" && (err != nil || n == 0) {
			return false
		}
	}
	return true
}

// decodePostgres returns the value of the part of a URL at sp. Each byte of a
// placeholder is a NUL in it, as it is in shape. In a template, "$$" stands for "$",
// but is left as it is: the value of "a$$b" is given as "a$$b".
func decodePostgres(shape string, sp span) (string, *syntaxError) {
	sp = trimSpaces(shape, sp)
	var sb strings.Builder
	for i := sp.start; i < sp.end; i++ {
		switch shape[i] {
		case ' ':
			return "", &syntaxError{"space must be written as %20", i}
		case '%':
			digits := shape[i+1 : min(i+3, sp.end)]
			if n := strings.IndexByte(digits, 0); n >= 0 && (n == 0 || isHexDigit(digits[0])) {
				i += n // The placeholder supplies the other digits.
				continue
			}
			c, err := strconv.ParseUint(digits, 16, 8)
			if err != nil || len(digits) != 2 || c == 0 {
				return "", &syntaxError{problemEscape, i}
			}
			sb.WriteByte(byte(c))
			i += 2
		default:
			sb.WriteByte(shape[i])
		}
	}
	return sb.String(), nil
}

// decodePostgresList returns the value of the hosts, or ports, of a URL. pgx joins
// them with commas before it decodes them, so "%2C" separates them too, and only
// the spaces at the ends of the list are dropped.
func decodePostgresList(shape string, spans []span) (string, *syntaxError) {
	texts := make([]string, len(spans))
	for i, sp := range spans {
		texts[i] = shape[sp.start:sp.end]
	}
	joined := strings.Join(texts, ",")
	list, err := decodePostgres(joined, span{0, len(joined)})
	if err == nil {
		return list, nil
	}

	// Turn the offset in joined into one in shape.
	for _, sp := range spans {
		if n := sp.end - sp.start; err.offset > n {
			err.offset -= n + 1
			continue
		}
		err.offset += sp.start
		break
	}
	return "", err
}

// trimSpaces returns sp without the spaces at its ends.
func trimSpaces(s string, sp span) span {
	for sp.start < sp.end && s[sp.start] == ' ' {
		sp.start++
	}
	for sp.start < sp.end && s[sp.end-1] == ' ' {
		sp.end--
	}
	return sp
}

// parsePostgresKeywords sets the parts of p, whose shape is a keyword string, such
// as "host=h user=alice".
func (p *parsed) parsePostgresKeywords() *syntaxError {
	s := p.shape
	for i := skipSpace(s, 0); i < len(s); i = skipSpace(s, i) {
		if end := indexFrom(s, i, pgSpace); isPlaceholders(s[i:end]) {
			i = end // It can supply any number of fields.
			continue
		}

		eq := indexFrom(s, i, "=")
		key := strings.TrimRight(s[i:eq], pgSpace)
		if eq == i {
			return &syntaxError{"'=' has no keyword", i}
		}
		if eq == len(s) || strings.ContainsAny(key, pgSpace) {
			return &syntaxError{"keyword has no '='", i}
		}

		value := span{start: skipSpace(s, eq+1)}
		value.end = value.start
		stop := pgSpace
		quoted := strings.HasPrefix(s[value.start:], "'")
		if quoted {
			value.end++
			stop = "'"
		}
		for value.end < len(s) && strings.IndexByte(stop, s[value.end]) < 0 {
			if s[value.end] == '\\' {
				value.end++ // It escapes the next byte.
			}
			value.end++
		}
		if quoted {
			if value.end >= len(s) {
				return &syntaxError{"quote isn't closed", value.start}
			}
			value.end++
		}
		value.end = min(value.end, len(s)) // The text can end with a backslash.

		p.addPostgresField(key, value, span{i, value.end}, quoted)
		i = value.end // After a quoted value, the next field needs no space.
	}
	return nil
}

// unescapePostgres returns the value of a field of a keyword string, without its
// quotes. In it, each backslash escapes the next byte.
func unescapePostgres(value string) string {
	var sb strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] == '\\' {
			i++
		}
		if i < len(value) {
			sb.WriteByte(value[i])
		}
	}
	return sb.String()
}

// postgresOptionArg matches an arg in the value of param "options".
var postgresOptionArg = regexp.MustCompile(`(?s)(?:\\.|[^\\[:space:]])+`)

// SplitPostgresOptions returns the args in the value of param "options". As the server
// does, it splits them at whitespace, unless there's a backslash before it. It leaves the
// backslashes in.
func SplitPostgresOptions(options string) []string {
	return postgresOptionArg.FindAllString(options, -1)
}

// indexFrom returns the offset of the first byte of s, from offset i on, that's in
// chars, or len(s) if there's none.
func indexFrom(s string, i int, chars string) int {
	if n := strings.IndexAny(s[i:], chars); n >= 0 {
		return i + n
	}
	return len(s)
}

// skipSpace returns the offset of the first byte of s, from offset i on, that isn't
// whitespace, or len(s) if there's none.
func skipSpace(s string, i int) int {
	return len(s) - len(strings.TrimLeft(s[i:], pgSpace))
}
