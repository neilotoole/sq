package location

import (
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// CheckSpans returns an error if a span of l, a location that parses, isn't inside
// the text, if its parts aren't in order, or if the whole of a param or field
// doesn't have its value at the end.
func CheckSpans(l Loc) error {
	p, _ := l.data().parse()
	size := len(l.data().text)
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
