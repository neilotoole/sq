package location

import (
	"net/url"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// CheckSpans returns an error if a span of l, a location that parses, isn't inside
// the text, if its parts aren't in order, or if the whole of a param or field
// doesn't have its value at the end.
func CheckSpans(l Loc) error {
	p, _ := l.data().parse()
	return checkSpans(p)
}

func checkSpans(p parsed) error {
	size := len(p.shape)
	if a := p.authority; a.start < 0 || a.end < a.start || a.end > size {
		return errz.Errorf("bad authority: %+v", a)
	}
	prev := 0 // The end of the part before.
	for i, pt := range p.parts {
		whole := pt.span
		if pt.kind == partParam {
			whole = pt.whole
		}
		if whole.start < prev || pt.start < whole.start || pt.end < pt.start || pt.end != whole.end || pt.end > size {
			return errz.Errorf("bad span in part %d: %+v", i, pt)
		}
		prev = pt.end
	}
	return nil
}

// PostgresSettings applies the parts of l, a Postgres location that parses, in
// order, as pgx does to make its settings map. It's here because it needs the
// parts, and the test that uses it can't be in package location: loccorpus
// imports that.
func PostgresSettings(l Loc) map[string]string {
	p, _ := l.data().parse()
	settings := map[string]string{}
	// As in pgx, there's one port for each host, and the lists are decoded after
	// they're joined.
	var hosts, ports []string
	setList := func(key string, list []string) {
		if joined := strings.Join(list, ","); joined != "" {
			settings[key], _ = decodePostgres(joined, span{0, len(joined)})
		}
	}

	for _, pt := range p.parts {
		raw := p.shape[pt.start:pt.end]
		val := unescapeKeyword(raw, pt.quoted)
		if p.isURL() {
			val, _ = decodePostgres(p.shape, pt.span)
		}
		switch pt.kind {
		case partHost:
			hosts, ports = append(hosts, raw), append(ports, "")
			setList("host", hosts)
			setList("port", ports)
		case partPort:
			ports[len(ports)-1] = raw
			setList("port", ports)
		case partUser, partPassword, partDatabase:
			if raw != "" {
				settings[partKindNames[pt.kind]] = val
			}
		case partParam:
			if p.isURL() || pt.key != "user" || val != "" {
				settings[pt.key] = val
			}
		case partFragment, partPath:
			// A Postgres location has none.
		}
	}
	return settings
}

// unescapeKeyword returns the value of a field of a keyword string.
func unescapeKeyword(raw string, quoted bool) string {
	if quoted {
		raw = raw[1 : len(raw)-1]
	}
	var sb strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' {
			if i++; i == len(raw) {
				break
			}
		}
		sb.WriteByte(raw[i])
	}
	return sb.String()
}

// parseURLText returns the parts of text, read by the URL grammar of typ. That's of a file's URL if
// typ is a document.
func parseURLText(typ drivertype.Type, text string, resolved bool) parsed {
	p := parsed{typ: typ, syntax: syntaxURL}
	rules := urlGrammars[typ]
	if isDocument(typ) {
		p.syntax, rules = syntaxHTTP, httpRules
	}
	if p.err = p.setShape(text, resolved); p.err == nil {
		p.err = p.parseURL(rules)
	}
	return p
}

// ParseURL returns the parts of text, which is resolved, read by the URL grammar of typ, and its
// params by their exact name. All of them are decoded. A kind of part that text doesn't have
// isn't in parts. There's one "host" and one "port" for each host, as net/url returns them: an IPv6
// host has its brackets, and a port has its ":", or is empty if there isn't one. A param that
// net/url drops isn't in params.
func ParseURL(typ drivertype.Type, text string) (parts, params url.Values, err error) {
	p := parseURLText(typ, text, true)
	if p.err != nil {
		return nil, nil, errz.Errorf("%s at offset %d", p.err.problem, p.err.offset)
	}
	if err = checkSpans(p); err != nil {
		return nil, nil, err
	}

	parts, params = url.Values{}, url.Values{}
	for _, pt := range p.parts {
		value := p.value(pt)
		switch pt.kind {
		case partHost:
			if text[pt.start-1] == '[' {
				value = "[" + value + "]"
			}
			parts.Add("host", value)
			parts.Add("port", "")
		case partPort:
			ports := parts["port"]
			ports[len(ports)-1] = ":" + value
		case partUser, partPassword, partDatabase, partFragment, partPath:
			parts.Set(partKindNames[pt.kind], value)
		case partParam:
			name := span{pt.whole.start, pt.start - 1}
			if pt.bare {
				if name, value = pt.whole, ""; strings.ContainsAny(text[pt.start:pt.end], ";=") {
					continue
				}
			}
			if key, bad := decodeURL(text, name, true); bad == nil {
				params.Add(key, value)
			}
		}
	}
	return parts, params, nil
}

// KeywordFields returns the name and value of each field of l, a keyword string of SQL Server, in
// order. The value of a field with no "=" is empty. It returns an error if l doesn't parse, or if
// CheckSpans does.
func KeywordFields(l Loc) ([][2]string, error) {
	if err := l.Err(); err != nil {
		return nil, err
	}
	p, _ := l.data().parse()
	if err := checkSpans(p); err != nil {
		return nil, err
	}

	var fields [][2]string
	for _, pt := range p.parts {
		name, _, _ := strings.Cut(p.shape[pt.whole.start:pt.whole.end], "=")
		value := ""
		if !pt.bare {
			value = p.value(pt)
		}
		fields = append(fields, [2]string{strings.TrimSpace(name), value})
	}
	return fields, nil
}

// PartValues returns the decoded value of each part of l, with its key. If l doesn't parse, or
// there's no grammar for it, it returns the text.
func PartValues(l Loc) []string {
	p, ok := l.data().parse()
	if !ok || p.err != nil {
		return []string{l.Reveal()}
	}
	values := make([]string, len(p.parts))
	for i, pt := range p.parts {
		values[i] = pt.key + "=" + p.value(pt)
	}
	return values
}
