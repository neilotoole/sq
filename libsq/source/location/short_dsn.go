package location

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// A dsnField points into the original string so redaction can preserve
// formatting, duplicate keys and the spelling of non-secret values.
type dsnField struct {
	key        string
	start, end int
	wrapped    bool
}

type dsnMatch struct {
	fullMask string
	spans    [][2]int
	mysqlCol int
	mysqlAt  int
	mysqlDB  int
	isMySQL  bool
	shorten  bool
}

// shortDSN runs before filepath.Base. A slash or backslash in a connection
// string can be data, an escape, or part of an embedded URL.
func shortDSN(loc string, typ drivertype.Type, sentinels []string) (string, bool) {
	m, ok := scanDSN(loc, typ, sentinels)
	if !ok {
		return "", false
	}
	if m.fullMask != "" {
		return m.fullMask, true
	}
	masked := maskSpans(loc, m.spans)
	if m.shorten && !strings.Contains(masked, "://") && strings.ContainsAny(masked, `/\`) {
		return shortFileName(filepath.Base(filepath.Clean(masked))), true
	}
	return masked, true
}

// redactDSN masks secrets in a schemeless keyword or native MySQL connection
// string without shortening file paths.
func redactDSN(loc string, typ drivertype.Type, sentinels []string) (string, bool) {
	m, ok := scanDSN(loc, typ, sentinels)
	if !ok {
		return "", false
	}
	if m.fullMask != "" {
		return m.fullMask, true
	}
	return maskSpans(loc, m.spans), true
}

// stripSecretsDSN removes secret values from a schemeless keyword or native
// MySQL connection string. If the connection string cannot be parsed safely
// (the same condition where redactDSN masks it in full), it returns "".
func stripSecretsDSN(loc string, typ drivertype.Type, sentinels []string) (string, bool) {
	m, ok := scanDSN(loc, typ, sentinels)
	if !ok {
		return "", false
	}
	if m.fullMask != "" {
		return "", true
	}
	if m.isMySQL {
		return stripMySQLDSN(loc, m.mysqlCol, m.mysqlAt, m.mysqlDB, sentinels), true
	}
	return replaceSpans(loc, m.spans, ""), true
}

func stripMySQLDSN(loc string, colon, at, dbStart int, sentinels []string) string {
	var spans [][2]int
	if !isOnlySentinels(loc[colon+1:at], sentinels) {
		spans = append(spans, [2]int{colon, at})
	}
	if base, query, ok := strings.Cut(loc[dbStart:], "?"); ok {
		spans = append(spans, urlSecretQueryValueSpans(query, dbStart+len(base)+1, sentinels, false, true)...)
	}
	return replaceSpans(loc, spans, "")
}

func scanDSN(loc string, typ drivertype.Type, sentinels []string) (dsnMatch, bool) {
	switch typ {
	case drivertype.CSV, drivertype.TSV, drivertype.JSON, drivertype.JSONA, drivertype.JSONL, drivertype.XLSX,
		drivertype.SQLite, drivertype.DuckDB:
		return dsnMatch{}, false
	case drivertype.Pg:
		return matchDSNFields(loc, "", scanPostgres(loc, sentinels), sentinels), true
	case drivertype.MSSQL:
		return scanSQLServerDSN(loc, sentinels), true
	case drivertype.MySQL, drivertype.None, drivertype.Rqlite, drivertype.ClickHouse,
		drivertype.Oracle, drivertype.Databricks, drivertype.Cassandra,
		drivertype.BigQuery:
		// Check for native MySQL DSNs and unrecognized keyword strings below.
	}

	if strings.HasPrefix(loc, "odbc:") {
		return scanSQLServerDSN(loc, sentinels), true
	}
	if colon, at, dbStart, ok := mysqlDSNBounds(loc); ok {
		isMySQL := typ == drivertype.MySQL ||
			!keywordKey.MatchString(strings.TrimSpace(loc)) ||
			!hasKeywordDSNStructure(loc, sentinels)
		if isMySQL {
			return dsnMatch{
				spans:    mysqlDSNSpans(loc, colon, at, dbStart, sentinels),
				isMySQL:  true,
				mysqlCol: colon,
				mysqlAt:  at,
				mysqlDB:  dbStart,
			}, true
		}
	}
	if !strings.Contains(loc, "=") {
		return dsnMatch{}, false
	}
	return scanUnknownDSN(loc, sentinels)
}

func scanSQLServerDSN(loc string, sentinels []string) dsnMatch {
	if dsn, ok := strings.CutPrefix(loc, "odbc:"); ok {
		return matchDSNFields(loc, "odbc:", scanDelimited(dsn, odbcSyntax, sentinels), sentinels)
	}
	return matchDSNFields(loc, "", scanADO(loc), sentinels)
}

// hasKeywordDSNStructure distinguishes keyword DSNs from native MySQL
// userinfo across the entire location. A MySQL username can contain '='
// (for example "app=reader:pw@tcp/db"), so we treat loc as a keyword DSN
// when its first key is a known DSN or secret key, when it parses as
// multiple Postgres assignments, when it contains a space-delimited secret
// assignment, or when any semicolon-separated segment carries an assignment.
func hasKeywordDSNStructure(loc string, sentinels []string) bool {
	trimmed := strings.TrimLeft(loc, ";"+pgSpace)
	firstKey, _, hasEq := strings.Cut(trimmed, "=")
	if !hasEq {
		return false
	}
	firstKey = strings.ToLower(strings.TrimSpace(firstKey))
	if isDSNKey(firstKey) {
		return true
	}
	if len(scanPostgres(loc, sentinels)) > 1 || hasSpaceSecretAssignment(loc) {
		return true
	}
	_, rest, hasSemi := strings.Cut(loc, ";")
	if !hasSemi {
		return false
	}
	for field := range strings.SplitSeq(rest, ";") {
		key, _, assigned := strings.Cut(field, "=")
		key = strings.TrimSpace(key)
		if assigned && key != "" && !strings.ContainsAny(key, `:/\?#@&"'{}`) {
			return true
		}
	}
	return false
}

func matchDSNFields(loc, prefix string, fields []dsnField, sentinels []string) dsnMatch {
	body := loc[len(prefix):]
	if len(fields) == 0 {
		if isOnlySentinels(strings.TrimSpace(body), sentinels) {
			return dsnMatch{}
		}
		return dsnMatch{fullMask: prefix + "xxxxx"}
	}
	var spans [][2]int
	for _, f := range fields {
		for _, sp := range fieldSpans(body, f, sentinels) {
			spans = append(spans, [2]int{sp[0] + len(prefix), sp[1] + len(prefix)})
		}
	}
	return dsnMatch{spans: spans}
}

const pgSpace = " \t\n\r\v\f"

// scanPostgres follows pgx keyword/value syntax. Only single quotes
// delimit a quoted value. The next key can start immediately after the
// closing quote. A backslash escapes the next byte in either form.
func scanPostgres(loc string, sentinels []string) []dsnField {
	var fields []dsnField
	for rest := strings.TrimLeft(loc, pgSpace); rest != ""; {
		// A template can supply a whole group of options. Skip only
		// standalone placeholders, then parse the remaining fields.
		if len(sentinels) > 0 {
			n := strings.IndexAny(rest, pgSpace)
			if n < 0 {
				n = len(rest)
			}
			if isOnlySentinels(rest[:n], sentinels) {
				rest = strings.TrimLeft(rest[n:], pgSpace)
				continue
			}
		}
		key, value, ok := strings.Cut(rest, "=")
		key = strings.TrimRight(key, pgSpace)
		if !ok || key == "" || strings.ContainsAny(key, pgSpace) {
			return nil
		}
		value = strings.TrimLeft(value, pgSpace)
		start := len(loc) - len(value)
		quoted := strings.HasPrefix(value, "'")
		i := 0
		if quoted {
			i++
		}
		for ; i < len(value); i++ {
			if value[i] == '\\' {
				if i+1 < len(value) {
					i++
				}
				continue
			}
			if quoted && value[i] == '\'' || !quoted && strings.IndexByte(pgSpace, value[i]) >= 0 {
				break
			}
		}
		if quoted {
			if i == len(value) {
				return nil
			}
			i++
		}
		fields = append(fields, dsnField{strings.ToLower(key), start, start + i, quoted})
		rest = strings.TrimLeft(value[i:], pgSpace)
	}
	return fields
}

type fieldSyntax struct {
	wrapper             *regexp.Regexp
	separators, openers string
	allowBareKey        bool
}

// scanDelimited consumes a complete list of assignments. ODBC permits
// bare keys. A bare key in a mixed string could instead be a filename,
// except for standalone placeholder sentinels (e.g. "${env:BASE};pwd=...").
func scanDelimited(loc string, syntax fieldSyntax, sentinels []string) []dsnField {
	var fields []dsnField
	for rest := loc; rest != ""; {
		rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
		if rest == "" {
			break
		}
		if strings.IndexByte(syntax.separators, rest[0]) >= 0 {
			rest = rest[1:]
			continue
		}
		eq := strings.IndexAny(rest, "="+syntax.separators)
		if eq < 0 || rest[eq] != '=' {
			tok := rest
			if eq >= 0 {
				tok = rest[:eq]
			}
			if !syntax.allowBareKey && !isOnlySentinels(strings.TrimSpace(tok), sentinels) {
				return nil
			}
			if eq < 0 {
				break
			}
			rest = rest[eq+1:]
			continue
		}
		if eq == 0 {
			return nil
		}
		key := strings.ToLower(strings.TrimSpace(rest[:eq]))
		if !syntax.allowBareKey && strings.ContainsAny(key, "\"'{}") {
			return nil
		}
		value := strings.TrimLeftFunc(rest[eq+1:], unicode.IsSpace)
		start := len(loc) - len(value)
		if value != "" && strings.IndexByte(syntax.openers, value[0]) >= 0 {
			closer := value[0]
			if closer == '{' {
				closer = '}'
			}
			if strings.IndexByte(value[1:], closer) < 0 {
				return nil
			}
		}
		m := syntax.wrapper.FindStringIndex(value)
		if m != nil {
			rest = strings.TrimLeftFunc(value[m[1]:], unicode.IsSpace)
			if rest != "" && strings.IndexByte(syntax.separators, rest[0]) < 0 {
				return nil
			}
			fields = append(fields, dsnField{key, start, start + m[1], true})
			continue
		}
		if value != "" && strings.IndexByte(syntax.openers, value[0]) >= 0 {
			return nil
		}
		n := syntax.valueEnd(value)
		raw := strings.TrimRightFunc(value[:n], unicode.IsSpace)
		fields = append(fields, dsnField{key, start, start + len(raw), false})
		rest = value[n:]
	}
	return fields
}

// scanADO follows go-mssqldb's ADO parser. Double quotes may start
// anywhere in a field. Two consecutive quotes leave the quote state
// unchanged. ADO accepts a bare key as a field with an empty value.
func scanADO(loc string) []dsnField {
	var fields []dsnField
	start := 0
	quoted := false
	for i := 0; i <= len(loc); i++ {
		if i < len(loc) {
			if loc[i] == '"' {
				quoted = !quoted
			}
			if loc[i] != ';' || quoted {
				continue
			}
		}
		key, value, ok := strings.Cut(loc[start:i], "=")
		start = i + 1
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimLeftFunc(value, unicode.IsSpace)
		offset := i - len(value)
		value = strings.TrimRightFunc(value, unicode.IsSpace)
		wrapped := len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"'
		fields = append(fields, dsnField{key, offset, offset + len(value), wrapped})
	}
	return fields
}

var (
	odbcSyntax = fieldSyntax{
		separators: ";", openers: "{", allowBareKey: true,
		wrapper: regexp.MustCompile(`^\{(?:}}|[^}])*}`),
	}

	// Untyped locations include mixed formats such as Server=db;token={...};label='...'.
	// Literal placeholder-shaped text inside braces consumes its own closing brace.
	keywordSyntax = fieldSyntax{
		separators: ";&", openers: `"'{`,
		wrapper: regexp.MustCompile(
			`^(?:'(?:\\[\s\S]|''|[^'\\])*'|"(?:""|[^"])*"|\{(?:\$\{[a-z][a-z0-9]*:[^}]+\}|}}|[^}])*\})`,
		),
	}
	keywordKey      = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]*(?:[ \t]+[a-zA-Z0-9_.-]+)*\s*=`)
	spaceAssignment = regexp.MustCompile(`\s+([a-zA-Z_][a-zA-Z0-9_.-]*)\s*=`)
)

func (syntax fieldSyntax) valueEnd(value string) int {
	for i := 0; i < len(value); i++ {
		if strings.IndexByte(syntax.separators, value[i]) < 0 {
			continue
		}
		// The ampersand in R&D is ordinary data.
		if value[i] != '&' || keywordKey.MatchString(strings.TrimLeft(value[i+1:], pgSpace)) {
			return i
		}
	}
	return len(value)
}

// skipLeadingSentinels skips standalone placeholder tokens separated by
// Postgres whitespace or semicolons, as scanPostgres and scanDelimited do
// for leading template fragments.
func skipLeadingSentinels(s string, sentinels []string) string {
	if len(sentinels) == 0 {
		return s
	}
	const seps = ";" + pgSpace
	for s != "" {
		n := strings.IndexAny(s, seps)
		if n < 0 {
			n = len(s)
		}
		if !isOnlySentinels(s[:n], sentinels) {
			break
		}
		s = strings.TrimLeft(s[n:], seps)
	}
	return s
}

// scanUnknownDSN handles callers with no driver. Only consider complete
// parses. A Postgres value can contain entire semicolon-separated pairs,
// and an ADO password can start inside what looks like a quoted label.
func scanUnknownDSN(loc string, sentinels []string) (dsnMatch, bool) {
	rest := skipLeadingSentinels(strings.TrimLeft(loc, ";"+pgSpace), sentinels)
	if !keywordKey.MatchString(rest) {
		return dsnMatch{}, false
	}

	pg := scanPostgres(loc, sentinels)
	fields := scanDelimited(loc, keywordSyntax, sentinels)

	// A lone key can absorb the entire input as its value in either
	// grammar. Prefer a complete list of fields. A lone Postgres
	// password can itself contain assignments, so always include it.
	if len(pg) == 1 && !pg[0].pgPassword() {
		pg = nil
	}
	if len(pg) > 1 && len(fields) == 1 && !fields[0].wrapped {
		fields = nil
	}
	if len(pg) == 0 && len(fields) == 0 {
		if isUnparsedSecretDSN(loc) {
			return dsnMatch{fullMask: "xxxxx"}, true
		}
		return dsnMatch{}, false
	}
	if len(pg) == 0 && !looksLikeDSN(loc, fields) {
		return dsnMatch{}, false
	}
	if len(pg) == 0 {
		// A broken Postgres quote or double-quoted Postgres password after
		// an earlier ';' or '&key=' can hide a secret assignment inside an
		// unwrapped field of the delimited parse.
		for _, f := range fields {
			if !f.wrapped && !IsSecretQueryParam(f.key) && hasSpaceSecretAssignment(loc[f.start:f.end]) {
				return dsnMatch{fullMask: "xxxxx"}, true
			}
		}
	}

	spans := candidateSpans(loc, fields, pg, sentinels, false)
	spans = append(spans, candidateSpans(loc, pg, fields, sentinels, true)...)
	if strings.Contains(loc, ";") {
		spans = append(spans, semicolonSpans(loc, sentinels)...)
	}

	shorten := true
	// An equals sign on either side of a space can also occur in
	// a path such as "year=2026/month=12 report=annual.csv".
	for _, f := range pg {
		if f.wrapped || isDSNKey(f.key) {
			shorten = false
			break
		}
	}
	// Preserve historical basename shortening for an unquoted path
	// such as Server=/tmp/socket. Never split inside a quoted field.
	if shorten {
		for _, f := range fields {
			if f.wrapped && strings.ContainsAny(loc[f.start:f.end], `/\`) {
				shorten = false
				break
			}
		}
	}
	return dsnMatch{spans: spans, shorten: shorten}, true
}

func hasSpaceSecretAssignment(loc string) bool {
	for _, m := range spaceAssignment.FindAllStringSubmatch(loc, -1) {
		if IsSecretQueryParam(m[1]) {
			return true
		}
	}
	return false
}

func (f dsnField) pgPassword() bool {
	return f.key == "password" || f.key == "sslpassword"
}

// semicolonSpans covers secrets that a mixed-separator parse can miss.
func semicolonSpans(loc string, sentinels []string) [][2]int {
	var spans [][2]int
	// An unquoted token can include "&key=value". Keep both
	// interpretations so a quoted value after '&' is covered too.
	if strings.Contains(loc, "&") {
		semi := keywordSyntax
		semi.separators = ";"
		for _, f := range scanDelimited(loc, semi, sentinels) {
			if IsSecretQueryParam(f.key) {
				spans = append(spans, fieldSpans(loc, f, sentinels)...)
			}
		}
	}
	// ADO reads single quotes and braces literally. Cover actual
	// SQL Server password keys even inside a mixed-format label.
	for _, f := range scanADO(loc) {
		switch f.key {
		case "password", "pwd", "change password":
			spans = append(spans, unknownFieldSpans(loc, f, sentinels)...)
		}
	}
	return spans
}

// candidateSpans merges two complete parses. A token-like label inside
// a wrapped value is ordinary text. A driver password always wins.
func candidateSpans(loc string, fields, other []dsnField, sentinels []string, postgres bool) [][2]int {
	var spans [][2]int
	for _, f := range fields {
		for len(other) > 0 && other[0].end <= f.start {
			other = other[1:]
		}
		if len(other) > 0 && !f.pgPassword() {
			o := other[0]
			if o.wrapped && (o.start < f.start || o.start == f.start && !f.wrapped) {
				continue
			}
			// When both parsers see a token at the same offset, take
			// its delimited value. Spaces can be part of the token.
			if postgres && !f.wrapped && f.start == o.start && IsSecretQueryParam(o.key) {
				continue
			}
		}
		spans = append(spans, unknownFieldSpans(loc, f, sentinels)...)
	}
	return spans
}

// Without a driver, a quote or brace may enclose additional text
// that a different parser reads as separate fields.
func unknownFieldSpans(loc string, f dsnField, sentinels []string) [][2]int {
	if !f.wrapped && IsSecretQueryParam(f.key) {
		if m := keywordSyntax.wrapper.FindStringIndex(loc[f.start:]); m != nil {
			f.end = max(f.end, f.start+m[1])
		}
	}
	return fieldSpans(loc, f, sentinels)
}

// A failed parse alone is insufficient evidence. A filename such as
// "host=west;report.csv" contains no credentials.
func isUnparsedSecretDSN(loc string) bool {
	key, value, _ := strings.Cut(loc, "=")
	first, _, _ := strings.Cut(value, ";")
	key = strings.ToLower(strings.TrimSpace(key))
	if !isDSNKey(key) && strings.ContainsAny(first, `/\`) {
		return false
	}
	return IsSecretQueryParam(key) ||
		len(redactRawSecretQueryValueSpans(loc, 0, nil)) > 0 ||
		hasSpaceSecretAssignment(loc) ||
		len(redactRawUserinfoSpans(loc)) > 0
}

func isDSNKey(key string) bool {
	switch key {
	case "data source", "database", "dbname", "driver", "dsn", "host", "server", "socket", "url":
		return true
	default:
		return IsSecretQueryParam(key)
	}
}

func isStrongDSNKey(key string) bool {
	switch key {
	case "data source", "database", "dbname", "driver", "dsn", "host", "server", "socket", "url",
		"password", "passwd", "pwd", "sslpassword":
		return true
	default:
		return false
	}
}

func looksLikeDSN(loc string, fields []dsnField) bool {
	quoted := false
	sawPath := false
	for _, f := range fields {
		if !sawPath && isDSNKey(f.key) {
			return true
		}
		if sawPath && (f.wrapped || isStrongDSNKey(f.key)) {
			return true
		}
		quoted = quoted || f.wrapped
		if !quoted && strings.ContainsAny(loc[f.start:f.end], `/\`) {
			// An unquoted directory such as year=2026/ can precede
			// a filename containing token=. A preceding quoted field
			// establishes a boundary, and a later wrapped field or
			// strong connection key still identifies a DSN.
			sawPath = true
		}
	}
	return false
}

// fieldSpans keeps each embedded URL or native MySQL DSN within its
// own field. A colon in Server=tcp:db and an @ in an application name
// cannot belong to the same userinfo.
func fieldSpans(loc string, f dsnField, sentinels []string) [][2]int {
	start, end := f.start, f.end
	if f.wrapped {
		start++
		end--
	}
	content := loc[start:end]
	if IsSecretQueryParam(f.key) {
		if f.start == f.end || isOnlySentinels(content, sentinels) {
			return nil
		}
		return [][2]int{{f.start, f.end}}
	}

	var spans [][2]int
	switch {
	case hasURLScheme(content):
		if hasAmbiguousUserinfo(content, sentinels) {
			return [][2]int{{start, end}}
		}
		spans = append(redactRawUserinfoSpans(content), urlDisplaySpans(content, sentinels)...)
		// In a connection field, the URL can also carry semicolon-
		// delimited parameters ahead of its query or fragment.
		path, _, _ := strings.Cut(content, "?")
		path, _, _ = strings.Cut(path, "#")
		spans = append(spans, redactRawSecretQueryValueSpans(path, 0, sentinels)...)
	case strings.Contains(content, "://"):
		// JDBC properties use semicolon-separated assignments.
		spans = append(redactRawUserinfoSpans(content), redactKeywordValueSpans(content, 0, sentinels)...)
	default:
		if colon, at, dbStart, ok := mysqlDSNBounds(content); ok {
			spans = mysqlDSNSpans(content, colon, at, dbStart, sentinels)
		} else if strings.Contains(content, "@") {
			spans = redactRawUserinfoSpans(content)
		}
	}
	for i := range spans {
		spans[i][0] += start
		spans[i][1] += start
	}
	return spans
}
