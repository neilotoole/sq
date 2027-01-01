package location

import (
	"slices"
	"strings"
	"unicode"
)

// This file reads a SQL Server keyword string as go-mssqldb does: see splitConnectionString and
// splitConnectionStringOdbc in msdsn/conn_str.go. For a SQL Server URL, see url.go.

// odbcPrefix is before the fields of an ODBC string. Any other keyword string is ADO.
const odbcPrefix = "odbc:"

// isSQLServerKeywords returns true if p is a keyword string of SQL Server.
func (p parsed) isSQLServerKeywords() bool {
	return p.syntax == syntaxADO || p.syntax == syntaxODBC
}

// parseADO sets the parts of p, whose shape is an ADO string, such as "server=db;uid=alice". It
// can't fail, because go-mssqldb accepts any text.
func (p *parsed) parseADO() {
	s := p.shape
	for i := 0; i < len(s); {
		whole := span{i, adoFieldEnd(s, i)}
		i = whole.end + 1
		whole = trimUnicodeSpaces(s, whole)
		if whole.start == whole.end || isPlaceholders(s[whole.start:whole.end]) {
			continue // Placeholders can supply any number of fields.
		}

		name, _, ok := strings.Cut(s[whole.start:whole.end], "=")
		if !ok {
			p.addBareField(name, whole)
			continue
		}
		value := trimUnicodeSpaces(s, span{whole.start + len(name) + len("="), whole.end})
		text := s[value.start:value.end]
		quoted := len(text) >= 2 && text[0] == '"' && text[len(text)-1] == '"'
		p.addField(strings.TrimSpace(name), value, whole, quoted)
	}
}

// adoFieldEnd returns the offset of the ";" that ends the field of s at offset i, or len(s) if
// there's none. A ";" in double quotes doesn't count. The quotes can start anywhere in the field,
// even in its name, and two together change nothing.
func adoFieldEnd(s string, i int) int {
	quoted := false
	for ; i < len(s) && (quoted || s[i] != ';'); i++ {
		if s[i] == '"' {
			quoted = !quoted
		}
	}
	return i
}

// parseODBC sets the parts of p, whose shape is an ODBC string, such as
// "odbc:server=db;uid={alice}".
func (p *parsed) parseODBC() *syntaxError {
	s := p.shape
	for i := len(odbcPrefix); i < len(s); {
		end := indexFrom(s, i, "=;")
		name := trimUnicodeSpaces(s, span{i, end})
		text := s[name.start:name.end]
		if end == len(s) || s[end] == ';' {
			i = end + 1
			if text != "" && !isPlaceholders(text) { // Placeholders can supply any number of fields.
				p.addBareField(text, name)
			}
			continue
		}
		if text == "" {
			return &syntaxError{"'=' has no keyword", end}
		}

		i = indexFrom(s, end, ";")
		value := trimUnicodeSpaces(s, span{end + 1, i})
		quoted := strings.HasPrefix(s[value.start:value.end], "{")
		if quoted {
			value.end = closingBrace(s, value.start+1)
			if value.end < 0 {
				return &syntaxError{"brace isn't closed", value.start}
			}
			i = indexFrom(s, value.end, ";")
			if after := trimUnicodeSpaces(s, span{value.end, i}); after.start < after.end {
				return &syntaxError{"text after a closing brace", after.start}
			}
		}
		p.addField(text, value, span{name.start, value.end}, quoted)
		i++
	}
	return nil
}

// closingBrace returns the offset after the "}" that ends the value in braces at offset i of s, or
// -1 if there's none. "}}" stands for "}".
func closingBrace(s string, i int) int {
	for {
		n := strings.IndexByte(s[i:], '}')
		if n < 0 {
			return -1
		}
		i += n + 1
		if !strings.HasPrefix(s[i:], "}") {
			return i
		}
		i++
	}
}

// trimUnicodeSpaces returns sp without the spaces, of any kind, at its ends.
func trimUnicodeSpaces(s string, sp span) span {
	text := strings.TrimLeftFunc(s[sp.start:sp.end], unicode.IsSpace)
	sp.start = sp.end - len(text)
	sp.end = sp.start + len(strings.TrimSpace(text))
	return sp
}

// unescapeSQLServer returns the value of a field of an ADO or ODBC string, which is quoted if it's
// in quotes or braces.
func unescapeSQLServer(value string, quoted bool) string {
	if quoted {
		end := value[len(value)-1:]
		value = strings.ReplaceAll(value[1:len(value)-1], end+end, end)
	}
	return string([]rune(value)) // As go-mssqldb does, this replaces each byte that isn't valid UTF-8.
}

// splitServer splits the value of the server field of a keyword string, such as
// `tcp:db\inst,1433`. It leaves out the protocol. The port is all that follows the first comma,
// and may not be a port at all.
func splitServer(value string) (host, instance, port string) {
	value, port, _ = strings.Cut(trimProtocol(value), ",")
	host, instance, _ = strings.Cut(value, `\`)
	return host, instance, port
}

// trimProtocol returns the value of the server field of a keyword string without its protocol.
func trimProtocol(value string) string {
	for _, protocol := range []string{"tcp:", "np:", "lpc:", "sm:", "admin:"} {
		if rest, ok := strings.CutPrefix(value, protocol); ok {
			return rest
		}
	}
	return value
}

// serverSecrets returns the words in value, which is that of a server field that's masked, and
// what go-mssqldb can take from it for the host, instance and port. Any of those can be a short
// number that's part of a password.
func serverSecrets(value string) []string {
	values := serverPieces(value)
	for trimmed := false; !trimmed; {
		host, instance, port := splitServer(value)
		values = append(values, host, instance, port)
		// If it's an ODBC string, or has more than one comma, a comma can be in the host or instance.
		host, instance, _ = strings.Cut(value, `\`)
		values = append(values, host, instance)

		// In an ODBC string, the protocol is part of the host. In an ADO string, there can be many.
		rest := trimProtocol(value)
		value, trimmed = rest, rest == value
	}
	for _, v := range values {
		values = append(values, strings.ToUpper(v)) // As go-mssqldb does to the instance.
	}
	return slices.DeleteFunc(values, isPunctuation) // Such as the host ".".
}

// isServerField returns true if pt is the server field of a keyword string of SQL Server, and has
// a value.
func (p parsed) isServerField(pt part) bool {
	return p.isSQLServerKeywords() && pt.key == "host" && !pt.bare
}

// hasBadServerPort returns true if pt is the server field of a keyword string, and what follows
// the comma isn't a port. An error can quote that.
func (p parsed) hasBadServerPort(pt part) bool {
	if !p.isServerField(pt) {
		return false
	}
	_, _, port := splitServer(p.value(pt))
	return strings.Trim(port, "0123456789") != "" && !isPlaceholders(port)
}
