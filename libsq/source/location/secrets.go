package location

import (
	"cmp"
	"encoding/base64"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// This file has the rules for which parts of a location are secret, and so are masked in
// errors and logs. In display.go are the rules for which parts of it are shown.

// HasSecret returns true if there's a password or other secret in l's text. If that's the text
// in sq.yml, the secret is in that file.
//
// It's anything that Display masks, except for a placeholder, an empty password, part of a
// file's path, such as "/data/10:30@home.csv", or an ordinary param of a file or its URL, such as
// "?schema=main" or "?page=2". For a driver that has a grammar, Display also masks some other text
// that isn't a secret, because it can't tell, and then HasSecret returns true too.
func (l Loc) HasSecret() bool {
	d := l.data()
	if p, ok := d.parse(); ok {
		if p.syntax == syntaxFile || p.syntax == syntaxHTTP {
			return p.fileHasSecret()
		}
		if p.err == nil && p.hasTail() {
			// Display masks all that follows a placeholder at the start, even if it's only the
			// name of the database, as in "${env:BASE}/sakila".
			return Parse(p.typ, p.withStart(d.text[p.prefix:])).HasSecret()
		}
		return p.masked() || slices.ContainsFunc(p.secrets(), func(pt part) bool {
			// Part of a user is masked only in case a placeholder has the ":" before a password.
			return (pt.kind != partUser || p.isTokenUser(pt.span)) &&
				pt.start < pt.end && !isPlaceholders(p.shape[pt.start:pt.end])
		})
	}

	mask := d.secretMask()
	if mask == nil {
		return false
	}

	// Look for the mask in the result. Don't compare it with the text, because masking can also
	// escape parts of a URL.
	const masked = "xxxxx"
	text := strings.ReplaceAll(d.text, masked, "yyyyy")
	// An empty password is masked too.
	if before, after, ok := strings.Cut(text, ":@"); ok && !passwordGoesOn(after) {
		text = before + "@" + after
	}
	if d.resolved {
		return strings.Contains(mask(text, nil), masked)
	}
	return strings.Contains(withPlaceholdersPreserved(withoutPasswordRefs(text), mask), masked)
}

// fileHasSecret is HasSecret for a file, or its URL. The path of a file never counts, even if
// display masks all of the location because of it, unless it's the URL of something else. The
// username in a URL doesn't count if the password is a placeholder, because then it isn't a token.
func (p *parsed) fileHasSecret() bool {
	if p.err == nil && p.prefix > 0 {
		p.prefix = 0
		p.err = p.parseFile() // Display masks the params too, so they aren't in p yet.
	}
	if p.err != nil || p.syntax == syntaxHTTP && p.masked() {
		return true
	}
	passwordRef := slices.ContainsFunc(p.parts, func(pt part) bool {
		return pt.kind == partPassword && isPlaceholders(p.shape[pt.start:pt.end])
	})
	return slices.ContainsFunc(p.secrets(), func(pt part) bool {
		switch pt.kind { //nolint:exhaustive
		case partPath:
			return false
		case partParam:
			return p.isSecretFileParam(pt)
		case partUser:
			return !passwordRef
		case partPassword:
			return pt.start < pt.end && !passwordRef
		default:
			return true
		}
	})
}

// isSecretFileParam returns true if pt, a param of a file or its URL that display masks, probably
// has a secret in it. Display masks each param that sq doesn't know, but most are ordinary, such as
// "?schema=main". So is one with an empty value, such as "?page=".
func (p parsed) isSecretFileParam(pt part) bool {
	if name, ok := strings.CutSuffix(p.shape[pt.start:pt.end], "="); ok && pt.bare && p.syntax == syntaxHTTP &&
		!strings.ContainsAny(name, ";%") {
		return false
	}
	if pt.bare || pt.class == ParamSecret || isSecretURLParam(pt.key, true) {
		return true // If it's bare, it can be the end of a password, or of another param.
	}
	_, after, colon := strings.Cut(p.value(pt), ":")
	return strings.Contains(after, "@") || colon && pt.key == "user"
}

// canRegister returns true if the value of pt, a param of a file or its URL that display masks, can
// be masked in an error. A short one is left out if it doesn't look like a secret, because it can
// be an ordinary word, such as the "main" in "?schema=main".
func (p parsed) canRegister(pt part) bool {
	const minLen = 8
	return p.isSecretFileParam(pt) || len(p.value(pt)) >= minLen
}

// withStart returns tail, which follows the placeholders that the location starts with, as if they
// are the start of a URL, or of a keyword string if tail continues one. A BigQuery location
// needs a dataset, so one is added if tail doesn't have the "/" before it.
func (p parsed) withStart(tail string) string {
	next := tail[0]
	switch {
	case p.typ == drivertype.Pg && strings.IndexByte(pgSpace, next) >= 0:
		return "host=h" + tail
	case p.typ == drivertype.MSSQL && next == ';':
		return "server=h" + tail
	case next == '&': // The URL has params already.
		tail = "?" + tail[1:]
	}
	start := string(p.typ) + "://h"
	if path, _, _ := strings.Cut(p.shape[p.prefix:], "?"); p.typ == drivertype.BigQuery &&
		!strings.Contains(path, "/") {
		start += "/d"
	}
	if urlGrammars[p.typ].needsPort && strings.IndexByte("/?#&", next) >= 0 {
		start += ":1"
	}
	return start + tail
}

// secretMask returns the func that masks the text's secrets, for a driver that has no grammar.
// It's nil if the text is the path of a document, which has no secrets.
func (d locData) secretMask() func(text string, sentinels []string) string {
	scheme, _, _ := strings.Cut(d.text, ":")
	isAbs := filepath.IsAbs(d.text) || strings.HasPrefix(d.text, "/")
	switch typ := string(d.typ); {
	case isFileDBScheme(typ), d.typ == drivertype.None && (isFileDBScheme(scheme) || isAbs):
		return maskSecretQueryParams // It's the path of a file, but it can have params.
	case d.typ == drivertype.None:
		return redactRaw
	case !slices.Contains(dbSchemes, typ) && !hasURLScheme(d.text):
		return nil
	case isAbs:
		// A server's keyword string that "sq add" took for a path: see isFpath. Display doesn't
		// mask the password in it.
		return redactBestEffortDisplay
	default:
		return redactRaw
	}
}

// passwordGoesOn returns true if text, which follows the "@" after what could be all of a URL's
// password, has the end of the password in it. For example, in "alice:@hunter2@h/d", the
// password is "@hunter2".
func passwordGoesOn(text string) bool {
	if end := strings.IndexAny(text, "/?#"); end >= 0 {
		text = text[:end]
	}
	return strings.Contains(text, "@")
}

// withoutPasswordRefs returns text without the placeholders that are masked because of where
// they are, and not because there's a secret with them:
//
//   - A password that's only placeholders, with the ":" before it. In an HTTP URL, the username
//     goes too, because it's masked in case it's a token, but here it isn't one.
//   - The quotes or braces around a value that's only placeholders.
//
// For example, "mysql://alice:${env:PW}@h" becomes "mysql://alice@h".
func withoutPasswordRefs(text string) string {
	refs, err := secret.RefSpans(text)
	if err != nil {
		return text
	}
	var out string
	pos := 0
	for i := 0; i < len(refs); i++ {
		start, end := refs[i][0], refs[i][1]
		for i+1 < len(refs) && refs[i+1][0] == end {
			i++
			end = refs[i][1]
		}
		before, after := text[pos:start], text[end:]
		if before == "" || after == "" {
			continue
		}
		switch last := len(before) - 1; before[last:] + after[:1] {
		case ":@":
			if passwordGoesOn(after[1:]) {
				continue
			}
			out = withoutHTTPUser(out + before[:last])
			pos = end
		case "{}", `""`, "''":
			out += before[:last] + text[start:end]
			pos = end + 1
		}
	}
	return out + text[pos:]
}

// withoutHTTPUser returns text, which is a URL up to the end of its username, without the
// username if it's an HTTP URL.
func withoutHTTPUser(text string) string {
	if !hasHTTPScheme(text) {
		return text
	}
	scheme, user, _ := strings.Cut(text, "://")
	literal, err := secret.ReplaceRefs(user, func(int, secret.Ref) string { return "" })
	if err != nil || strings.ContainsAny(literal, ":/?#@") {
		return text
	}
	return scheme + "://"
}

// RegisterSecrets adds the secrets in l, which is resolved, to s. Arg refValues has the value of
// each placeholder in the location that l was resolved from.
//
// If l is Ambiguous, that includes every word that could be part of the password, other than
// the driver's name. For a URL that isn't Postgres's, the first word after the scheme isn't
// added either, because it's usually the user or host.
//
// If l isn't Ambiguous, a value isn't added if it's the same as the user, host, database or
// driver, because an error has to be able to name those. Nor is the value of a placeholder, if
// Display shows it, or if it's too ordinary to be a secret.
func (l Loc) RegisterSecrets(s *secret.Scrubber, refValues []string) {
	d := l.data()
	p, ok := d.parse()
	if ok {
		d.typ = p.typ // It can be known from the scheme.
	}
	shown := newShownText(l)
	ambiguous := l.Ambiguous()

	var values []string
	for _, ref := range refValues {
		// The driver can change the text of l, as when a URL is taken for a file path. Then an
		// error might not quote the value of the placeholder, but the password in it is the same.
		for _, v := range append(urlPasswords(d.typ, ref), ref) {
			if ambiguous || !isOrdinary(v) && !shown.has(v) {
				values = append(values, v)
			}
		}
	}

	var names []string
	switch {
	case ok && ambiguous:
		names = []string{string(p.typ)}
		if p.typ != drivertype.Pg {
			values = append(values, p.secretValues(d.text, shown)...)
		}
		if p.isURL() && p.syntax != syntaxPostgresURL || p.syntax == syntaxFile {
			values = append(values, p.ambiguousURLSecrets(d.text)...)
		} else {
			values = append(values, p.ambiguousSecrets(d.text)...)
		}
	case ok:
		names = p.names()
		values = append(values, p.secretValues(d.text, shown)...)
	case ambiguous:
		// Not d.names, because ParseFields can take part of the password for the host or name.
		names = []string{string(d.typ)}
		values = append(values, d.maskedSecrets(shown)...)
		values = append(values, d.ambiguousSecrets()...)
	default:
		names = d.names()
		values = append(values, d.maskedSecrets(shown)...)
	}
	if p.typ == drivertype.ClickHouse || p.typ == drivertype.Rqlite { // They can use HTTP.
		// Without the hosts, because net/url rejects a list of hosts that have ports.
		authority := d.text[p.authority.start:p.authority.end]
		hosts := p.authority.start + strings.LastIndexByte(authority, '@') + 1
		noHosts := locData{typ: p.typ, text: d.text[:hosts] + d.text[p.authority.end:]}
		values = append(values, noHosts.httpLogins()...)
	}
	if p.syntax == syntaxHTTP {
		values = append(values, d.httpLogins()...)
	}
	if p.typ == drivertype.DuckDB {
		values = append(values, d.duckDBProxyLogins()...)
	}
	if d.typ == drivertype.MSSQL {
		// go-mssqldb changes the case of some values before it quotes them: "encrypt" to lower
		// case, and the instance to upper case. The instance is secret only if l is ambiguous, or
		// if what follows it isn't a port: see serverSecrets.
		for _, v := range values {
			values = append(values, strings.ToLower(v))
			if ambiguous {
				values = append(values, strings.ToUpper(v))
			}
		}
	}
	if ambiguous {
		// A piece can be only punctuation, which would be masked in all other text too.
		values = slices.DeleteFunc(values, isPunctuation)
	}
	s.AddExcept(names, values...)
}

// shownText is what Display returns for a location, as it is and percent-decoded.
type shownText [2]string

func newShownText(l Loc) shownText {
	text := l.Display()
	return shownText{text, decodeEscapes(text)}
}

// has returns true if v is in the text as a whole word.
func (t shownText) has(v string) bool {
	v = strings.TrimSpace(v) // As the scrubber does.
	return secret.HasWord(t[0], v) || secret.HasWord(t[1], v)
}

// hasLogin returns true if password is in the text as the password of a login.
func (t shownText) hasLogin(password string) bool {
	login := ":" + password + "@"
	return strings.Contains(t[0], login) || strings.Contains(t[1], login)
}

// names returns the values in p that aren't masked, even if a secret is the same: the
// driver, user, hosts and database. For SQL Server, that's also the instance, and for a file, its
// name.
func (p parsed) names() []string {
	names := []string{string(p.typ)}
	var hosts []string
	for _, pt := range p.parts {
		value := p.value(pt)
		switch {
		case pt.kind == partParam && (pt.bare || pt.class != ParamSafe || p.hasBadServerPort(pt)):
			// It has no value, or display masks it.
		case pt.kind == partUser && p.isTokenUser(pt.span):
			// Display masks it.
		case pt.kind == partHost:
			hosts = append(hosts, value)
		case pt.kind == partPath:
			name := filepath.Base(value)
			names = append(names, value, name, strings.TrimSuffix(name, filepath.Ext(name)))
		case p.isServerField(pt):
			host, instance, _ := splitServer(value)
			names = append(names, value, host, instance)
		case pt.key == "host":
			names = append(names, value)
			names = append(names, strings.Split(value, ",")...)
		case pt.kind == partUser, pt.kind == partDatabase, pt.key == "user", pt.key == "database":
			names = append(names, value)
		}
	}
	list := strings.Join(hosts, ",")
	names = append(names, list)
	return append(names, strings.Split(list, ",")...) // An encoded comma separates hosts too.
}

// secretValues returns the secrets in text, which p was parsed from: the values that display
// masks, if it doesn't mask all of text.
func (p parsed) secretValues(text string, shown shownText) []string {
	var values []string
	for _, pt := range p.secrets() {
		value := p.value(pt)
		isLogin := pt.kind == partUser || pt.kind == partPassword || pt.kind == partPath
		if !isLogin && pt.class == ParamUnlisted && isOrdinary(value) &&
			!isSecretURLParam(pt.key, hasHTTPScheme(text)) {
			continue
		}
		if (p.syntax == syntaxFile || p.syntax == syntaxHTTP) && pt.kind == partParam && !p.canRegister(pt) {
			continue
		}
		typed := text[pt.start:pt.end]
		if pt.quoted {
			typed = typed[1 : len(typed)-1]
		}
		if pt.kind == partPath {
			value = decodeEscapes(value) // An error can have it decoded if it's from a URL.
		}
		for _, v := range []string{value, typed} {
			values = append(values, v)
			values = append(values, urlPasswords(p.typ, v)...)
			if pt.bare || pt.kind == partFragment || p.isPastedCredentials(pt) {
				// It can have other params or values in it.
				values = append(values, pieces(p.typ, v)...)
			}
			if p.isServerField(pt) {
				values = append(values, serverSecrets(v)...)
			}
		}
		if p.typ == drivertype.Pg && pt.key == "options" {
			values = append(values, optionSecrets(value, shown)...)
		}
	}
	return values
}

// optionSecrets returns the secrets in the value of Postgres param "options", such as
// "-c work_mem=64MB --role=x". The server quotes the value of a setting on its own. It also
// quotes a word that it doesn't expect, such as the end of a value that has a space in it.
func optionSecrets(options string, shown shownText) []string {
	var values []string
	for _, arg := range SplitPostgresOptions(options) {
		arg = unescapePostgres(arg)
		if strings.HasPrefix(arg, "-") && len(arg) <= 2 {
			continue // A flag.
		}
		setting := arg
		if strings.HasPrefix(arg, "-c") || strings.HasPrefix(arg, "--") {
			setting = arg[2:]
		}
		name, value, ok := strings.Cut(setting, "=")
		if !ok {
			name, value = "", setting
		}
		name = strings.ReplaceAll(name, "-", "_") // As the server does.
		if ClassifyParam(drivertype.Pg, name) != ParamSafe && !isOrdinary(value) && !shown.has(value) {
			values = append(values, value)
			if !ok {
				values = append(values, arg)
			}
		}
		values = append(values, urlPasswords(drivertype.Pg, value)...)
	}
	return values
}

// ambiguousSecrets returns every word in text, which p was parsed from, that could be part of
// the password, and text itself.
func (p parsed) ambiguousSecrets(text string) []string {
	if p.isURL() {
		_, text, _ = strings.Cut(text, "://")
	}
	if p.syntax == syntaxODBC {
		text = strings.TrimPrefix(text, odbcPrefix)
	}
	values := []string{text}
	texts := []string{text, decodeEscapes(text)}
	for _, pt := range p.parts {
		value := p.value(pt)
		texts = append(texts, value)
		if p.masked() && p.isServerField(pt) { // Otherwise, secretValues has these, if it's masked.
			values = append(values, serverSecrets(value)...)
		}
	}
	for _, t := range texts {
		values = append(values, pieces(p.typ, t)...)
		if p.isSQLServerKeywords() {
			values = append(values, serverPieces(t)...)
		}
	}
	return values
}

// serverPieces is like pieces, for all or part of a keyword string of SQL Server. A backslash also
// ends a word, because it's before the name of an instance, and so does a brace.
func serverPieces(text string) []string {
	text = unescapeSQLServer(text, false)
	return pieces(drivertype.MSSQL, strings.NewReplacer(`\`, "/", "{", "/", "}", "/").Replace(text))
}

// ambiguousURLSecrets is like ambiguousSecrets, for a URL that isn't Postgres's. It leaves out
// the first word after the "//", so that an error can name the user or host. If there's no "//",
// the first word can be anything, so it's not left out.
func (p parsed) ambiguousURLSecrets(text string) []string {
	start := p.authority.start
	if i := strings.Index(text, "://"); p.syntax == syntaxFile && i >= 0 {
		start = i + len("://")
	}
	text = text[start:]
	var values []string
	for _, rest := range []string{
		text, decodeEscapes(text),
		decodeEscapes(strings.ReplaceAll(text, "+", " ")), // As in a param.
		// As in a param in the path of a MySQL URL, which is decoded twice.
		decodeEscapes(strings.ReplaceAll(decodeEscapes(text), "+", " ")),
	} {
		if start > 0 {
			end := indexFrom(rest, 0, wordDelims+"%") // The "%" can be of an encoded ":".
			rest = rest[min(end+1, len(rest)):]
		}
		values = append(values, ambiguousPieces(p.typ, rest)...)
		// If the host has brackets, net/url can quote what's in them or after them.
		values = append(values, strings.FieldsFunc(rest, func(r rune) bool {
			return strings.ContainsRune("/?#@[]", r)
		})...)
	}
	return values
}

// ambiguousPieces returns each piece of text, which is the end of a URL of driver typ, that
// could be the password or part of it.
func ambiguousPieces(typ drivertype.Type, text string) []string {
	values := pieces(typ, text)
	if at := max(strings.LastIndexByte(text, '@'), strings.LastIndex(text, "%40")); at >= 0 {
		values = append(values, text[:at])
	}
	return append(values, strings.FieldsFunc(text, func(r rune) bool {
		return strings.ContainsRune("/?#@", r)
	})...)
}

// wordDelims has the characters that end a word in a location.
const wordDelims = `/?#@:&=;,'"` + pgSpace

// pieces returns the words in text, which is all or part of a location of driver typ. It leaves
// out an ordinary value, and the name of a param that sq knows.
func pieces(typ drivertype.Type, text string) []string {
	if typ != drivertype.Pg {
		text = dropParamNames(typ, text)
	}
	var words []string
	for start := 0; start < len(text); {
		end := indexFrom(text, start, wordDelims)
		word := text[start:end]
		isName := end < len(text) && text[end] == '=' && ClassifyParam(typ, word) != ParamUnlisted
		if !isName && !isOrdinary(word) {
			words = append(words, word)
		}
		start = end + 1
	}
	return words
}

// dropParamNames returns text without the name of each param that sq knows, which can have a
// space in it.
func dropParamNames(typ drivertype.Type, text string) string {
	names := paramNameRegex
	isKnown := func(name string) bool { return slices.Contains(paramNames, strings.ToLower(name)) }
	if paramClasses[typ] != nil {
		names = classifiedNameRegex
		isKnown = func(name string) bool { return ClassifyParam(typ, strings.TrimSpace(name)) != ParamUnlisted }
	}
	return names.ReplaceAllStringFunc(text, func(match string) string {
		delim, name := "", match[:len(match)-1]
		if strings.IndexByte("?&;", match[0]) >= 0 {
			delim, name = name[:1], name[1:]
		}
		if isKnown(decodeEscapes(strings.ReplaceAll(name, "+", " "))) {
			return delim
		}
		return match
	})
}

// classifiedNameRegex matches the name of a param or field, with the characters around it, for a
// driver that has a grammar. For the others, paramNameRegex matches the name of a URL's param.
var (
	classifiedNameRegex = regexp.MustCompile(`(?:^|[?&;])[^?&;=]*=`)
	paramNameRegex      = regexp.MustCompile(`[?&][^?&=]*=`)
)

// paramNames has the names of params, in lower case, for the drivers that have no grammar: what
// each driver's ConnParams returns, and the common names of the params for a login. An error can
// quote these. Any other name could be part of a password, as in "alice:pa?ss=word@h". When a
// driver gets a grammar, take its names out.
var paramNames = []string{
	// Login.
	"database", "fedauth", "password", "pwd", "server", "uid", "user", "user id", "userid", "username",
}

// isOrdinary returns true if value is only punctuation, a boolean, or a number of up to three
// digits, or if it's empty. Such a value is unlikely to be a secret, and masking it would make
// other text hard to read.
func isOrdinary(value string) bool {
	value = strings.TrimSpace(value) // As the scrubber does.
	if isPunctuation(value) {
		return true
	}
	if _, err := strconv.ParseBool(value); err == nil {
		return true
	}
	switch strings.ToLower(value) {
	case "on", "off", "yes", "no":
		return true
	default:
		return len(value) <= 3 && strings.Trim(value, "0123456789") == ""
	}
}

// isPunctuation returns true if value has no letter or digit.
func isPunctuation(value string) bool {
	return !strings.ContainsFunc(value, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
}

// urlPasswords returns the password in value, which is all or part of a location of driver
// typ, if value has a URL or a login in it: as it's typed, percent-decoded, and the pieces of
// it. The URL can have no scheme, as in "//alice:hunter2@h".
func urlPasswords(typ drivertype.Type, value string) []string {
	var values []string
	scheme, rest, ok := strings.Cut(value, "://")
	if ok {
		values = loginPasswords(typ, rest, true)
	}
	if !ok || strings.HasPrefix(value, "//") || strings.Contains(scheme, "@") {
		// Value has no scheme. If it has a "://", that's in the password or after the login.
		rest, ok = strings.CutPrefix(value, "//")
		values = append(values, loginPasswords(typ, rest, ok)...)
	}
	return values
}

// loginPasswords returns the password of the login that text starts with, as urlPasswords
// does. If isURL, the host can be missing, as in "alice:hunter2": then the password is where a
// port should be.
func loginPasswords(typ drivertype.Type, text string, isURL bool) []string {
	end := strings.LastIndexByte(text, '@')
	noHost := end < 0
	if noHost {
		if !isURL {
			return nil // It can be a host and port, or other text with a ":".
		}
		end = indexFrom(text, 0, "/?#")
	}
	_, password, _ := strings.Cut(text[:end], ":")
	if noHost && (strings.HasPrefix(text, "[") || portRegex.MatchString(password)) {
		return nil // It's an IPv6 address or a port.
	}
	return append(pieces(typ, password), password, decodeEscapes(password))
}

// portRegex matches what follows the first host and its ":" in a URL with no login: a port, and
// then any other hosts, each with a port, as in "5432,db2:5433".
var portRegex = regexp.MustCompile(`^\d+(?:,(?:\[[^\[\],]*\]|[^:,\[\]]+):\d+)*$`)

// names is like parsed.names, for a driver that has no grammar.
func (d locData) names() []string {
	names := []string{string(d.typ)}
	if fields, err := ParseFields(d.text); err == nil {
		names = append(names, fields.User, fields.Hostname, fields.Name)
	}
	return names
}

// maskedSecrets returns the passwords and secret params that Display masks in a URL or a file
// path, for a driver that has no grammar. Each is as it's typed, and as net/url decodes it.
// A login is also as HTTP sends it. Display also masks the username of an HTTP URL, and the
// password in a keyword string, but those aren't here yet.
func (d locData) maskedSecrets(shown shownText) []string {
	var values []string
	logins := redactRawUserinfoSpans(d.text)
	for _, sp := range logins {
		password := d.text[sp[0]:sp[1]]
		// The pattern for a file path also matches the "1" in "mysql://alice:hunter2:1@h".
		inside := slices.ContainsFunc(logins, func(other [2]int) bool {
			return other != sp && other[0] <= sp[0] && sp[1] <= other[1]
		})
		if !inside && !shown.hasLogin(password) {
			values = append(values, password, decodeEscapes(password))
		}
	}
	for _, sp := range secretQueryAndFragmentSpans(d.text, nil, hasURLScheme(d.text)) {
		value := d.text[sp[0]:sp[1]]
		if d.text[sp[0]-1] != '=' { // A param with no "=", such as "?1" or "?tls".
			name := decodeEscapes(strings.ReplaceAll(value, "+", " "))
			if isOrdinary(name) || slices.Contains(paramNames, strings.ToLower(name)) {
				continue
			}
		}
		// To net/url, a "#" ends the value, but another library can take it for part of it.
		beforeHash, _, _ := strings.Cut(value, "#")
		for _, typed := range []string{value, beforeHash} {
			decoded := decodeEscapes(strings.ReplaceAll(typed, "+", " "))
			values = append(values, typed, decoded)
			values = append(values, urlPasswords(d.typ, typed)...)
			values = append(values, urlPasswords(d.typ, decoded)...)
		}
	}
	return append(values, d.httpLogins()...)
}

// httpLogins returns the logins in a URL as an HTTP client sends them, because a server or
// proxy can quote the header.
func (d locData) httpLogins() []string {
	u, err := url.Parse(d.text)
	if err != nil {
		return nil
	}
	var logins []string
	user := u.User.Username()
	password, _ := u.User.Password()
	if d.typ == drivertype.ClickHouse {
		params := u.Query()
		if proxy, err := url.Parse(params.Get("http_proxy")); err == nil && proxy.User != nil {
			proxyPassword, _ := proxy.User.Password()
			logins = append(logins, basicAuth(proxy.User.Username(), proxyPassword))
		}
		if params.Has("username") {
			user = params.Get("username")
		}
		if params.Has("password") {
			password = params.Get("password")
		}
		user = cmp.Or(user, "default") // As ClickHouse's library does.
	}
	// The username of a file's URL can be a token.
	isFile := hasHTTPScheme(d.text) && d.typ != drivertype.ClickHouse
	if password != "" || isFile && user != "" {
		logins = append(logins, basicAuth(user, password))
	}
	return logins
}

// duckDBProxyLogins is like httpLogins, for DuckDB, whose httpfs and azure extensions send a login
// to a proxy. It's in two params, and case doesn't matter in their names.
func (d locData) duckDBProxyLogins() []string {
	_, query, _ := strings.Cut(d.text, "?")
	query, _, _ = strings.Cut(query, "#")
	params, _ := url.ParseQuery(query)
	values := map[string][]string{}
	for name, v := range params {
		name = strings.ToLower(name)
		values[name] = append(values[name], v...)
	}

	var logins []string
	for _, names := range [][2]string{
		{"http_proxy_username", "http_proxy_password"},
		{"azure_proxy_user_name", "azure_proxy_password"},
	} {
		for _, password := range values[names[1]] {
			if password == "" {
				continue
			}
			for _, user := range values[names[0]] {
				logins = append(logins, basicAuth(user, password))
			}
		}
	}
	return logins
}

// basicAuth returns a login as it is in the header of an HTTP request.
func basicAuth(user, password string) string {
	return base64.StdEncoding.EncodeToString([]byte(user + ":" + password))
}

// ambiguousSecrets returns every piece of a URL that could be part of the password, for a
// driver that has no grammar.
func (d locData) ambiguousSecrets() []string {
	_, rest, _ := strings.Cut(d.text, "://")
	var values []string
	for _, text := range []string{rest, decodeEscapes(rest)} {
		_, text, _ = strings.Cut(text, ":")
		values = append(values, ambiguousPieces(d.typ, text)...)
	}
	return values
}
