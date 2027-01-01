package location

import (
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// This file has the rules for which parts of a location are shown. All output is
// the original text with some spans replaced.

// masked returns true if the whole location is masked, because the text doesn't
// parse, or because part of the password could be in any part of it.
func (p parsed) masked() bool {
	if p.err != nil || p.hide || p.hasPathLogin() {
		return true
	}
	for _, pt := range p.parts {
		text := p.shape[pt.start:pt.end]
		switch pt.kind {
		case partParam:
			// If sq knows the name, it can have a space in it, as "user id" does. The name of an HTTP
			// param can have any character, as in "$limit" and "f[a]".
			if p.syntax != syntaxHTTP && !isDocument(p.typ) && pt.class == ParamUnlisted &&
				strings.ContainsFunc(pt.key, func(r rune) bool { return !isNameRune(r) }) {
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
				pt.kind == partUser && strings.Contains(text, "?") ||
				pt.kind == partDatabase && p.hasPathDelim(pt) {
				return true
			}
		case partPort, partFragment, partPath:
			// If a port isn't valid, err or hide is set. For a path, see hasPathLogin.
		}
	}
	// For BigQuery, parseBigQuery has its own rule, which sets hide.
	return p.syntax != syntaxBigQuery && p.isURL() && p.hasLateAt()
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
// can be typed for the ":", as in Oracle's "alice/hunter2@h". A fragment counts as part of
// the path, and so does a param that's masked whole, because either can be the end of a
// password, as in "alice:hun@ter?2@h/d".
//
// In the HTTP URL of a file, an "@" in the path is ordinary if there's no ":" before it, as in
// "https://h/npm/pkg@1.2/a.csv". There, a placeholder for the host doesn't count as a ":".
//
// An IPv6 address in brackets can't be a login, but "dba::2024" can: it's also a user, and the
// start of a password.
func (p parsed) hasLateAt() bool {
	authority, rest := p.shape[p.authority.start:p.authority.end], p.shape[p.authority.end:]
	path, _, _ := strings.Cut(rest, "?")
	if p.syntax == syntaxURL || p.syntax == syntaxHTTP {
		beforeHash, fragment, _ := strings.Cut(rest, "#")
		path, _, _ = strings.Cut(beforeHash, "?")
		if p.syntax == syntaxHTTP && !strings.Contains(authority, ":") {
			path = "" // An "@" in it is ordinary.
		}
		texts := []string{path, "#", fragment}
		for _, pt := range p.parts {
			if pt.bare && pt.class == ParamUnlisted {
				texts = append(texts, "?", p.shape[pt.start:pt.end])
			}
		}
		path = strings.Join(texts, "")
	}
	inBrackets := !p.bareIPv6 && p.everyHost(isIPv6)
	if p.userinfo {
		// An "@" in the value of a param is ordinary.
		return strings.Contains(authority, ":") && containsAtSign(path) && !inBrackets
	}
	delims := ":"
	if p.syntax != syntaxHTTP {
		delims += "\x00" // A placeholder can supply the ":".
	}
	if colon := strings.IndexAny(authority, delims); colon >= 0 {
		return containsAtSign(authority[colon:]+rest) && !inBrackets
	}
	// "%40" doesn't count, because the name of a database can have one.
	return authority != "" && strings.Contains(path, "@") && !p.everyHost(func(host string) bool {
		return isIPv6(host) || p.isSocket(host)
	})
}

// everyHost returns true if is returns true for every host of a URL's authority.
func (p parsed) everyHost(is func(host string) bool) bool {
	return !slices.ContainsFunc(p.parts, func(pt part) bool {
		return pt.kind == partHost && !is(p.value(pt))
	})
}

// isSocket returns true if the driver's library reads host as the path of a socket.
func (p parsed) isSocket(host string) bool {
	return p.typ == drivertype.Pg && isPostgresSocket(host)
}

func isIPv6(host string) bool {
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Is6()
}

// value returns the value of pt as the driver's library reads it, with a placeholder's
// bytes as NUL. The path of a file is as it's typed, even if it's in a SQLite "file:" URI.
func (p parsed) value(pt part) string {
	text := p.shape[pt.start:pt.end]
	if pt.kind == partPath && (p.syntax == syntaxFile || p.objectStore) {
		return text
	}
	switch p.syntax {
	case syntaxPostgresURL:
		text, _ = decodePostgres(p.shape, pt.span)
	case syntaxPostgresKeywords:
		if pt.quoted {
			text = text[1 : len(text)-1]
		}
		text = unescapePostgres(text)
	case syntaxURL, syntaxBigQuery, syntaxFile, syntaxHTTP:
		decoded, err := decodeURL(p.shape, pt.span, pt.kind == partParam)
		if err != nil { // net/url drops this param.
			decoded = decodeEscapes(strings.ReplaceAll(text, "+", " "))
		}
		text = decoded
	case syntaxADO, syntaxODBC:
		text = unescapeSQLServer(text, pt.quoted)
	}
	return text
}

// windowsDrive matches the drive at the start of a Windows path.
var windowsDrive = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

// hasLogin returns true if the value of pt has "://" in it, or a ":" with an "@"
// after it. In a param or field, a user or host with a password after it, such as
// "alice:hunter2", counts too. So does the user of a URL that has no password: in
// "alice%3Ahunter2@h", the ":" is encoded. If the URL has a password, the ":" can be
// in the user's name, as in Amazon Redshift's "IAM:alice". For MySQL it can't, because
// the library takes what follows it for the password.
func (p parsed) hasLogin(pt part) bool {
	value := p.value(pt)
	if p.isFilePath(pt) {
		// It can be a Windows path, such as "C:\Users\a@b.com".
		value = windowsDrive.ReplaceAllString(value, "")
	}
	_, after, colon := strings.Cut(value, ":")
	if strings.Contains(after, "@") || strings.Contains(value, "://") {
		return true
	}
	if pt.kind == partUser {
		return colon && (p.typ == drivertype.MySQL || !p.hasURLPassword())
	}
	switch strings.ToLower(pt.key) {
	case "user":
		return colon
	case "host":
		if p.isServerField(pt) {
			host, instance, _ := splitServer(value)
			return strings.Contains(value, "@") || p.hasPassword(host) || strings.Contains(instance, ":")
		}
		return slices.ContainsFunc(strings.Split(value, ","), p.hasPassword)
	default:
		return false
	}
}

// hasPathDelim returns true if the path of a MySQL URL has a "?" or "/" that's percent-encoded.
// dburl decodes the path before go-sql-driver splits it, so in "sales%3Fapp_token%3Dx", what
// follows the "?" is a param.
func (p parsed) hasPathDelim(path part) bool {
	if p.typ != drivertype.MySQL {
		return false
	}
	typed, value := p.shape[path.start:path.end], p.value(path)
	return strings.Contains(value, "?") || strings.Count(value, "/") > strings.Count(typed, "/")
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
func (p parsed) hasPassword(host string) bool {
	if p.isSocket(host) {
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
	if p.syntax == syntaxHTTP {
		return false // Display masks every param.
	}
	return slices.ContainsFunc(p.parts, func(pt part) bool {
		switch pt.key {
		case "user", "host", "database":
			return p.hasMore(pt)
		default:
			return p.isKeywords() && p.hasFields(pt) && pt.class == ParamSafe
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
	value := p.value(pt)
	if p.isFilePath(pt) {
		_, value, _ = strings.Cut(value, "?") // A "=" before it is in the name of a directory.
	}
	return strings.Contains(value, "=")
}

// isFilePath returns true if pt is a param whose value is the path of a file or directory.
func (p parsed) isFilePath(pt part) bool {
	switch p.typ { //nolint:exhaustive
	case drivertype.BigQuery:
		return strings.EqualFold(pt.key, "credentials_file")
	case drivertype.Cassandra:
		switch strings.ToLower(pt.key) {
		case "tls_ca", "tls_cert", "tls_key":
			return true
		}
	case drivertype.DuckDB:
		switch strings.ToLower(pt.key) {
		case "ca_cert_file", "extension_directories", "extension_directory", "extension_repository_directory",
			"home_directory", "secret_directory", "temp_directory":
			return true
		}
	}
	return false
}

// secrets returns the text to mask, if the whole location isn't masked. Each is a
// URL's password that isn't only placeholders, the end of its user, its fragment, the value of a param or field, or a
// password in the path of a file.
func (p parsed) secrets() []part {
	var secrets []part
	for _, pt := range p.parts {
		switch pt.kind {
		case partPassword:
			if !isPlaceholders(p.shape[pt.start:pt.end]) {
				secrets = append(secrets, pt)
			}
		case partUser:
			if pt.span = p.userTail(pt.span); pt.start < pt.end {
				secrets = append(secrets, pt)
			}
		case partParam:
			if p.isSecret(pt) {
				secrets = append(secrets, pt)
			}
		case partFragment:
			if text := p.shape[pt.start:pt.end]; text != "" && !isPlaceholders(text) {
				secrets = append(secrets, pt)
			}
		case partPath:
			if p.syntax == syntaxFile {
				secrets = append(secrets, p.pathPasswords(pt)...)
			}
		case partHost, partPort, partDatabase:
		}
	}
	return secrets
}

// userTail returns the part of a URL's user that's masked: if there's no password,
// it's what follows the first placeholder, which can supply the ":". For Databricks and HTTP, see
// isTokenUser.
func (p parsed) userTail(user span) span {
	if p.isTokenUser(user) {
		return user
	}
	if p.syntax == syntaxHTTP || len(p.refs) == 0 || p.refs[0].end > user.end || p.shape[user.end] == ':' {
		return span{user.end, user.end}
	}
	return span{p.refs[0].end, user.end}
}

// isTokenUser returns true if the user of a Databricks URL is probably the access token, which
// should be the password. The user is always "token", so if it's something else and there's no
// password, the token was typed in its place. The user in the HTTP URL of a file can always be a
// token, other than Azure's "abfss://container@account/file", where it's the container.
func (p parsed) isTokenUser(user span) bool {
	if p.objectStore && hasScheme(p.shape, "abfss", true) && p.shape[user.end] == '@' {
		return false
	}
	if p.syntax == syntaxHTTP {
		name := p.shape[user.start:user.end]
		return name != "" && !isPlaceholders(name)
	}
	if p.typ != drivertype.Databricks || p.hasURLPassword() {
		return false
	}
	name := p.value(part{kind: partUser, span: user})
	return name != "" && name != dbxPATUser && !isPlaceholders(name)
}

// isSecret returns true if the value of a param or field is masked.
func (p parsed) isSecret(pt part) bool {
	if pt.bare {
		return pt.class == ParamUnlisted // Otherwise, it's only a name.
	}
	sp := pt.span
	if !p.isKeywords() {
		sp = trimSpaces(p.shape, sp)
	} else if pt.quoted {
		sp = span{sp.start + 1, sp.end - 1}
	}
	value := p.shape[sp.start:sp.end]
	if pt.class == ParamSafe && strings.EqualFold(pt.key, "port") {
		return !p.isPortList(sp)
	}
	if value == "" || isPlaceholders(value) {
		return false
	}
	return pt.class != ParamSafe || p.hasMore(pt) || p.hasBadServerPort(pt) ||
		p.isBadBillingProject(pt) || p.isPastedCredentials(pt)
}

// isPortList returns true if the text at sp is a placeholder, or has only digits
// and commas.
func (p parsed) isPortList(sp span) bool {
	if slices.Contains(p.refs, sp) {
		return true
	}
	value := p.shape[sp.start:sp.end]
	if p.isURL() {
		value = p.value(part{kind: partParam, span: sp})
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
	case p.syntax == syntaxPostgresURL:
		scheme, _, _ := strings.Cut(text, "://")
		return scheme + "://" + mask
	case (p.isURL() || p.syntax == syntaxFile) && Scheme(text) != "":
		return Scheme(text) + "://" + mask
	case text == "":
		return ""
	default:
		return mask
	}
}

// short returns a URL as "user@host:port/database", with each part as display
// shows it. If there's no user, there's no "@". The database is the one that the driver's
// library uses, which can be from a param. The path of a SQL Server URL is the instance, so
// the database is shown only if there's no path. For rqlite and Cassandra, an empty path is left
// out, with its "/". For Databricks, see shortDatabricks, and for a file, shortFile and shortHTTP.
// For a keyword string, it returns the same as display.
func (p parsed) short(text string) string {
	if p.isKeywords() || p.masked() || p.prefix > 0 {
		return p.display(text)
	}
	if p.syntax == syntaxFile {
		return p.shortFile(text)
	}
	if p.syntax == syntaxHTTP {
		return p.shortHTTP(text)
	}
	if p.typ == drivertype.Databricks {
		return p.shortDatabricks(text)
	}

	var user, path string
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
			path = text[pt.start:pt.end]
		case partHost, partPort, partParam, partFragment, partPath:
		}
	}
	if user != "" {
		user += "@"
	}
	short := user + text[rest.start:rest.end]
	if path == "" && (p.typ == drivertype.Rqlite || p.typ == drivertype.Cassandra) {
		short = strings.TrimSuffix(short, "/")
	}
	database, ok := p.databaseParam(text)
	switch {
	case !ok:
	case p.typ == drivertype.ClickHouse:
		short = strings.TrimSuffix(strings.TrimSuffix(short, path), "/")
		if database != "" { // If it's empty, the server chooses the database.
			short += "/" + database
		}
	case path == "" && database != "":
		short = strings.TrimSuffix(short, "/") + "/" + database
	}
	return short
}

// databaseParam returns the value, as display shows it, of the param that sets the database
// of a SQL Server or ClickHouse URL, if there is one. For ClickHouse, that's the first param
// named "database", and it can have no "=". For SQL Server, it's the last one, in upper or
// lower case. Its key isn't enough to find it: go-mssqldb ignores "initial catalog" in a URL.
func (p parsed) databaseParam(text string) (database string, ok bool) {
	for _, pt := range p.parts {
		if pt.kind != partParam || pt.key != "database" {
			continue
		}
		name, value := span{pt.whole.start, pt.start - len("=")}, text[pt.start:pt.end]
		switch {
		case pt.bare:
			name, value = pt.whole, ""
		case p.isSecret(pt):
			value = "xxxxx"
		}
		typed, _ := decodeURL(p.shape, name, true)
		switch {
		case p.typ == drivertype.ClickHouse && typed == "database":
			return value, true
		case p.typ == drivertype.MSSQL && strings.EqualFold(typed, "database") && !pt.bare:
			database, ok = value, true
		}
	}
	return database, ok
}

// stripped returns text, which p was parsed from, without what display masks. It
// returns "" if display masks all of it, or all that follows a placeholder, or if
// it would mask all of the result. It also does if display masks part of a file's path, because
// the rest is the path of another file.
func (p parsed) stripped(text string) string {
	if p.masked() || p.hasTail() {
		return ""
	}

	empty := ""
	if p.syntax == syntaxPostgresKeywords {
		empty = "''" // Without the quotes, the next field would become the value.
	}
	var spans [][2]int
	for _, pt := range p.secrets() {
		if pt.kind == partPath {
			return ""
		}
		if pt.kind == partUser && isPlaceholders(p.shape[pt.start:pt.end]) {
			continue
		}
		if pt.kind == partPassword || pt.kind == partFragment {
			pt.start-- // the ":" or "#"
		}
		if pt.kind == partUser && p.isTokenUser(pt.span) {
			// Remove the "@" too, and what's before it: a ":", or for HTTP, the password.
			pt.end = p.authority.start + strings.LastIndexByte(p.shape[p.authority.start:p.authority.end], '@') + 1
		}
		spans = append(spans, [2]int{pt.start, pt.end})
	}
	text = replaceSpans(text, spans, empty)

	// If p has no placeholders, text is the same whether it's resolved or not.
	d := locData{typ: p.typ, text: text, resolved: len(p.refs) == 0}
	if again := d.parse(); again.masked() {
		return ""
	}
	return text
}
