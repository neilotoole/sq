package location

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// This file reads the path of a file: a SQLite or DuckDB database, which can have params, or a
// document, such as a CSV file.

// isFileDB returns true if typ's locations are the paths of database files.
func isFileDB(typ drivertype.Type) bool {
	return typ == drivertype.SQLite || typ == drivertype.DuckDB
}

// isDocument returns true if typ's locations are the paths, or HTTP URLs, of documents.
func isDocument(typ drivertype.Type) bool {
	switch typ { //nolint:exhaustive
	case drivertype.CSV, drivertype.TSV, drivertype.JSON, drivertype.JSONA, drivertype.JSONL, drivertype.XLSX:
		return true
	default:
		return false
	}
}

var (
	// urlScheme matches the start of a URL. If there's only one letter before the ":", it's a
	// Windows drive.
	urlScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]+://`)

	// pathStart matches the start of text that's a path, and not a login. The "file:" is that of a
	// SQLite URI.
	pathStart = regexp.MustCompile(`^(?:[/\\]|\.\.?[/\\]|[A-Za-z]:[/\\]|file:|:memory:)`)

	// hostStart matches what's before the host of a URL that's in a path. "sq add" cleans the path of
	// a database, so "https://h" can be a directory named "https:" with "h" in it.
	hostStart = regexp.MustCompile(`://|(?:^|[/\\])[A-Za-z][A-Za-z0-9+.-]+:/{1,2}`)

	// passwordField and loginField match a field of a server's connection string. The string can
	// follow a directory, because "sq add" makes a path absolute.
	passwordField = regexp.MustCompile(fieldStart + `(?:password|pwd)\s*=`)
	loginField    = regexp.MustCompile(fieldStart + `(?:user|user\s+id|uid|username|host|server)\s*=`)
)

const fieldStart = `(?i)(?:^|[\s/\\;&?,]|odbc:)`

// parseFile sets the parts of p, whose shape is the path of a file.
//
// The path of a database ends at its first "?", and can have a "#". The path of a document is all
// of the text. But if that starts with a placeholder, which can supply the start of a URL, a "?"
// starts params too. A placeholder can also supply a "?", and then what follows it can start
// with "&".
func (p *parsed) parseFile() *syntaxError {
	s := p.shape
	start := 0
	if isFileDB(p.typ) {
		if after, ok := strings.CutPrefix(s, string(p.typ)+":"); ok {
			start = len(s) - len(strings.TrimPrefix(after, "//"))
		}
	}
	if start == 0 && urlScheme.MatchString(s) {
		if isFileDB(p.typ) {
			return &syntaxError{"doesn't start with '" + string(p.typ) + "://'", -1}
		}
		return &syntaxError{"unsupported scheme", -1}
	}

	refsEnd := len(s) - len(strings.TrimLeft(s, "\x00"))
	end := len(s)
	switch {
	case refsEnd > 0 && strings.HasPrefix(s[refsEnd:], "&"):
		end = refsEnd
	case refsEnd > 0, isFileDB(p.typ):
		end = indexFrom(s, start, "?")
	}
	p.parts = append(p.parts, part{kind: partPath, span: span{start, end}})
	if end == len(s) {
		return nil
	}

	hash := indexFrom(s, end, "#")
	for i := end + 1; i < hash; {
		param := span{i, indexFrom(s[:hash], i, "&")}
		p.addURLParam(param, urlRules{})
		i = param.end + 1
	}
	if hash < len(s) {
		p.parts = append(p.parts, part{kind: partFragment, span: span{hash + 1, len(s)}})
	}
	return nil
}

// hasPathLogin returns true if a login could be in the path of a file in a way that hides where
// its password ends. That's so for a server's connection string, for a path that has a URL with a
// login in it, and for a path that follows "duckdb://", or another scheme, and doesn't start as a
// path does. In "duckdb://alice:hun/ter2@h/d", the password is "hun/ter2". It can also have a "?"
// in it, so an "@" in a param counts, if there's a ":" where that of a login would be.
func (p parsed) hasPathLogin() bool {
	if p.syntax != syntaxFile || len(p.parts) == 0 {
		return false
	}
	file := p.parts[0]
	name, params := p.shape[file.start:file.end], p.shape[file.end:]

	if passwordField.MatchString(name) && loginField.MatchString(name) {
		return true
	}
	for rest := name; ; {
		at := hostStart.FindStringIndex(rest)
		if at == nil {
			break
		}
		start, after := strings.TrimLeft(rest[at[0]:at[1]], `/\`), rest[at[1]:]
		if strings.EqualFold(start, "file:/") {
			rest = after // It's a SQLite URI, which has no host.
			continue
		}
		// If there's no ":" in the host, there's no password that can have a "/" in it, so an "@"
		// after the host is part of a name, as in "https://h/me@1.2/x.duckdb".
		host, _, _ := strings.Cut(after, "/")
		host = decodeEscapes(host)
		if strings.Contains(host, "@") || strings.Contains(host, ":") && containsAtSign(after+params) {
			return true
		}
		rest = after
	}
	if !strings.HasSuffix(p.shape[:file.start], "://") || pathStart.MatchString(name) || urlScheme.MatchString(name) {
		return false
	}
	_, rest, ok := strings.Cut(name, ":")
	return ok && containsAtSign(rest+params)
}

// pathPasswords returns the parts of a file's path that are masked: each password in text such
// as "alice:hunter2@h", unless it's only placeholders.
func (p parsed) pathPasswords(file part) []part {
	name := p.shape[file.start:file.end]
	start := file.start + len(windowsDrive.FindString(name)) // Its ":" isn't before a password.
	var passwords []part
	for _, sp := range redactRawUserinfoSpans(p.shape[start:file.end]) {
		pt := part{kind: partPath, span: span{start + sp[0], start + sp[1]}}
		if !isPlaceholders(p.shape[pt.start:pt.end]) {
			passwords = append(passwords, pt)
		}
	}
	return passwords
}

// shortHTTP returns the last part of the decoded path of text, a file's URL that p was parsed from,
// or the host if there's no path.
func (p parsed) shortHTTP(text string) string {
	base := func(s string, _ []string) string { return path.Base("/" + decodeEscapes(s)) }
	var short string
	for _, pt := range p.parts {
		if pt.kind != partHost && pt.kind != partPath {
			continue
		}
		name := text[pt.start:pt.end]
		if len(p.refs) == 0 {
			name = base(name, nil)
		} else {
			name = withPlaceholdersPreserved(name, base) // A placeholder can have a "/" in it.
		}
		if name != "/" {
			short = name
		}
	}
	return short
}

// shortFile returns the last part of the path in text, which p was parsed from, as display
// shows it.
func (p parsed) shortFile(text string) string {
	file := p.parts[0]
	if file.start == file.end {
		return p.display(text) // As for "sqlite3://", which the user can have typed by mistake.
	}
	var spans [][2]int
	for _, pt := range p.pathPasswords(file) {
		spans = append(spans, [2]int{pt.start - file.start, pt.end - file.start})
	}
	base := func(name string, _ []string) string {
		if isFileDB(p.typ) {
			return path.Base(name)
		}
		return filepath.Base(filepath.Clean(name))
	}
	name := maskSpans(text[file.start:file.end], spans)
	if len(p.refs) == 0 {
		return base(name, nil)
	}
	return withPlaceholdersPreserved(name, base) // A placeholder can have a "/" in it.
}
