package location

import (
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// This file has the rules for which parts of a location are secret, and so are masked in
// errors and logs. In display.go are the rules for which parts of it are shown.

// RegisterSecrets adds the secrets in l, which is resolved, to s. Arg refValues has the value of
// each placeholder in the location that l was resolved from.
//
// If l is Ambiguous, that includes every word that could be part of the password, other than
// the driver's name. Otherwise, a value isn't added if it's the same as the user, host,
// database or driver, because an error has to be able to name those. Nor is the value of a
// placeholder, if Display shows it, or if it's too ordinary to be a secret.
func (l Loc) RegisterSecrets(s *secret.Scrubber, refValues []string) {
	d := l.data()
	shown := newShownText(l)
	ambiguous := l.Ambiguous()

	var values []string
	for _, ref := range refValues {
		// The driver can change the text of l, as when a URL is taken for a file path. Then an
		// error might not quote the value of the placeholder, but the password in it is the same.
		for _, v := range append(urlPasswords(ref), ref) {
			if ambiguous || !isOrdinary(v) && !shown.has(v) {
				values = append(values, v)
			}
		}
	}

	var names []string
	p, ok := d.parse()
	switch {
	case ok && ambiguous:
		names = []string{string(drivertype.Pg)}
		values = append(values, p.ambiguousSecrets(d.text)...)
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
	if ambiguous {
		// A piece can be only punctuation, which would be masked in all other text too.
		values = slices.DeleteFunc(values, func(v string) bool { return !strings.ContainsFunc(v, isAlnum) })
	}
	s.AddExcept(names, values...)
}

func isAlnum(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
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
// driver, user, hosts and database.
func (p parsed) names() []string {
	names := []string{string(drivertype.Pg)}
	var hosts []string
	for _, pt := range p.parts {
		value := p.value(pt)
		switch {
		case pt.kind == partHost:
			hosts = append(hosts, value)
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

// secretValues returns the secrets in text, which p was parsed from, if it isn't ambiguous.
func (p parsed) secretValues(text string, shown shownText) []string {
	var values []string
	for _, pt := range p.secrets() {
		value := p.value(pt)
		if pt.kind == partParam && ClassifyParam(drivertype.Pg, pt.key) == ParamUnlisted && isOrdinary(value) {
			continue
		}
		typed := text[pt.start:pt.end]
		if pt.quoted {
			typed = typed[1 : len(typed)-1]
		}
		values = append(values, value, typed)
		values = append(values, urlPasswords(value)...)
		if pt.key == "options" {
			values = append(values, optionSecrets(value, shown)...)
		}
	}
	return values
}

// optionSecrets returns the secrets in the value of param "options", such as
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
		values = append(values, urlPasswords(value)...)
	}
	return values
}

// ambiguousSecrets returns every word in text, which p was parsed from, that could be part of
// the password, and text itself.
func (p parsed) ambiguousSecrets(text string) []string {
	if p.url {
		_, text, _ = strings.Cut(text, "://")
	}
	values := append([]string{text}, pieces(text)...)
	values = append(values, pieces(decodeEscapes(text))...)
	for _, pt := range p.parts {
		values = append(values, pieces(p.value(pt))...)
	}
	return values
}

// pieces returns the words in text, which is all or part of a location. It leaves out an
// ordinary value, and the name of a param that sq knows.
func pieces(text string) []string {
	const delims = `/?#@:&=;,'"` + pgSpace
	var words []string
	for start := 0; start < len(text); {
		end := indexFrom(text, start, delims)
		word := text[start:end]
		isName := end < len(text) && text[end] == '=' && ClassifyParam(drivertype.Pg, word) != ParamUnlisted
		if !isName && !isOrdinary(word) {
			words = append(words, word)
		}
		start = end + 1
	}
	return words
}

// isOrdinary returns true if value is empty, a boolean, or a number of up to three digits.
// Such a value is unlikely to be a secret, and masking it would make other text hard to read.
func isOrdinary(value string) bool {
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

// urlPasswords returns the password in value, if value has a URL in it: as it's typed,
// percent-decoded, and the pieces of it.
func urlPasswords(value string) []string {
	_, rest, _ := strings.Cut(value, "://")
	at := strings.LastIndexByte(rest, '@')
	if at < 0 {
		return nil
	}
	_, password, _ := strings.Cut(rest[:at], ":")
	return append(pieces(password), password, decodeEscapes(password))
}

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
// Display also masks the username of an HTTP URL, and the password in a keyword string, but
// those aren't here yet.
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
		if d.text[sp[0]-1] != '=' && isOrdinary(value) {
			continue // A param with no "=", such as "?1".
		}
		// To net/url, a "#" ends the value, but another library can take it for part of it.
		beforeHash, _, _ := strings.Cut(value, "#")
		for _, typed := range []string{value, beforeHash} {
			decoded := decodeEscapes(strings.ReplaceAll(typed, "+", " "))
			values = append(values, typed, decoded)
			values = append(values, urlPasswords(typed)...)
			values = append(values, urlPasswords(decoded)...)
		}
	}
	return values
}

// ambiguousSecrets returns every piece of a URL that could be part of the password, for a
// driver that has no grammar.
func (d locData) ambiguousSecrets() []string {
	_, rest, _ := strings.Cut(d.text, "://")
	var values []string
	for _, text := range []string{rest, decodeEscapes(rest)} {
		_, text, _ = strings.Cut(text, ":")
		values = append(values, pieces(text)...)
		if at := max(strings.LastIndexByte(text, '@'), strings.LastIndex(text, "%40")); at >= 0 {
			values = append(values, text[:at])
		}
		values = append(values, strings.FieldsFunc(text, func(r rune) bool {
			return strings.ContainsRune("/?#@", r)
		})...)
	}
	return values
}
