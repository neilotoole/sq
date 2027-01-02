package location

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/httpz"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// Loc is a source location, such as a DSN, URL or file path, which can have a
// secret in it. Formatting or logging a Loc shows it redacted, and encoding it
// fails unless MarshalAs chose the text. Reveal returns the raw text.
//
// A Loc's text is either as it's stored in sq.yml, where ${scheme:path} is a
// placeholder (see Parse), or resolved, where it's literal (see ParseLiteral).
//
// A Loc is immutable, and the zero Loc is valid and has no text. Loc isn't
// comparable with ==: use Equal.
//
// Don't call Reveal through a type parameter, or through an unnamed struct or
// interface type, such as struct{ Loc } or interface{ Reveal() string }. The lint
// rule that limits which files may call it can't see those. Nor does it see a call
// through a function value, such as the one that output.Printing.LocText returns,
// or one in a file that isn't built on Linux, where CI runs lint.
//
// A failing require.Equal on a Loc, or on a struct that holds one, prints the
// raw text in its diff, so tests with real credentials shouldn't compare that
// way.
type Loc struct {
	_ [0]func() // makes Loc non-comparable: use Equal
	// Two pointers, because fmt ignores Loc's methods if it's in an unexported field, and then
	// verbs such as %s print what the first pointer points to.
	p **locData
}

// locData is the contents of a Loc. Don't add anything that's filled after
// construction, such as a cache, because Locs with equal contents must be equal
// according to reflect.DeepEqual.
type locData struct {
	typ  drivertype.Type
	text string

	// mask holds resolved values that come from placeholders in a URL path,
	// and that Display, String and Short mask.
	mask *maskValues

	// marshalText is the text that MarshalAs chose, if marshalChosen.
	marshalText string

	resolved      bool
	marshalChosen bool
}

// maskValues are the values of placeholders in a URL path of a template.
type maskValues struct {
	values []string
}

// newLoc returns the Loc that holds d.
func newLoc(d locData) Loc {
	if d == (locData{}) {
		// So that it's equal to the zero Loc according to reflect.DeepEqual.
		return Loc{}
	}
	p := &d
	return Loc{p: &p}
}

// data returns a copy of l's contents.
func (l Loc) data() locData {
	if l.p == nil {
		return locData{}
	}
	return **l.p
}

// Parse returns the Loc for text as it's stored in sq.yml, in which ${scheme:path} is a
// placeholder and "$$" is a literal "$".
func Parse(typ drivertype.Type, text string) Loc {
	return newLoc(locData{typ: typ, text: text})
}

// ParseLiteral returns the Loc for resolved text, in which "$" has no special meaning.
func ParseLiteral(typ drivertype.Type, text string) Loc {
	return newLoc(locData{typ: typ, text: text, resolved: true})
}

// ParseLiteralMasked is like ParseLiteral, and also masks values in Display,
// String and Short. It's for text resolved from a template, where values are
// the placeholders' resolved values.
func ParseLiteralMasked(typ drivertype.Type, text string, values []string) Loc {
	d := locData{typ: typ, text: text, resolved: true}
	if len(values) > 0 {
		d.mask = &maskValues{values: values}
	}
	return newLoc(d)
}

// URLPathRefValues returns the values in values, the resolved values of l's
// placeholders, that belong to placeholders in the path of an HTTP URL.
func (l Loc) URLPathRefValues(values []string) []string {
	d := l.data()
	p := d.parse()
	if p.syntax != syntaxHTTP || p.err != nil || len(values) != len(p.refs) {
		return nil
	}
	var out []string
	for _, pt := range p.parts {
		if pt.kind != partPath {
			continue
		}
		for i, ref := range p.refs {
			if i >= len(values) {
				break
			}
			if ref.start >= pt.start && ref.end <= pt.end {
				out = append(out, values[i]) //nolint:gosec // i is bounded by the check above.
			}
		}
	}
	return out
}

// Type returns the driver type, which can be drivertype.None.
func (l Loc) Type() drivertype.Type {
	return l.data().typ
}

// WithType returns a Loc of type typ with l's text, resolved if l is. It doesn't
// keep the text that MarshalAs chose.
func (l Loc) WithType(typ drivertype.Type) Loc {
	d := l.data()
	return newLoc(locData{typ: typ, text: d.text, resolved: d.resolved, mask: d.mask})
}

// WithText returns a Loc of l's type with text, resolved if l is. It doesn't
// keep the text that MarshalAs chose.
func (l Loc) WithText(text string) Loc {
	d := l.data()
	return newLoc(locData{typ: d.typ, text: text, resolved: d.resolved})
}

// Resolved returns true if l's text is literal, rather than a placeholder
// template.
func (l Loc) Resolved() bool {
	return l.data().resolved
}

// IsZero returns true if l is the zero Loc, which has nothing to encode. It's
// here for omitempty and omitzero: without it, goccy, which writes sq.yml, sees
// a struct with no exported field and silently leaves every Loc out.
func (l Loc) IsZero() bool {
	return l.p == nil
}

// Empty returns true if l has no text, or only whitespace.
func (l Loc) Empty() bool {
	return strings.TrimSpace(l.data().text) == ""
}

// Equal returns true if l and other have the same text. Nothing else is
// compared.
func (l Loc) Equal(other Loc) bool {
	return l.data().text == other.data().text
}

// Refs returns the placeholders in l's text, in order. A resolved Loc has none.
// It returns an error if a placeholder is malformed.
func (l Loc) Refs() ([]secret.Ref, error) {
	d := l.data()
	if d.resolved {
		return nil, nil
	}
	return secret.ExtractRefs(d.text)
}

// Err returns why l doesn't parse, without quoting it, or nil if it does.
//
// If l isn't resolved, its placeholders can supply what's missing, so an error
// doesn't mean that it can't be used. If l is resolved, the error doesn't say where the problem is,
// because the user can't see the resolved text.
func (l Loc) Err() error {
	d := l.data()
	p := d.parse()
	if d.resolved && p.err != nil {
		p.err = &syntaxError{p.err.problem, -1}
	}
	return p.invalid()
}

// invalid returns the error that Err returns.
func (p parsed) invalid() error {
	if p.err == nil {
		return nil
	}
	switch {
	case p.syntax == syntaxHTTP && hasHTTPScheme(p.shape):
		return errz.Errorf("invalid HTTP location: %s", p.err.reason())
	case isUnknown(p.typ): // It isn't shown, because the user can have typed a location in its place.
		return errz.Errorf("invalid location: %s", p.err.reason())
	default:
		return errz.Errorf("invalid %s location: %s", p.typ, p.err.reason())
	}
}

// InvalidReason returns why the library of l's driver can't parse l, which is resolved, or "" if
// sq can't tell. It never quotes l, other than the name of a param. Arg libErr is the library's
// error, which can quote a secret, and accepts returns true if the library can parse text.
//
// If libErr's text is one of known, that's the reason. Otherwise, if l doesn't parse, it's the
// reason that Err gives. Otherwise, it's "invalid param {name}" for the first param without which
// the library accepts l. If libErr is about a file, the reason that the OS gives is added.
//
// A param isn't named if it has no "=", or if l is Ambiguous, because its name can then be part of
// a password.
func (l Loc) InvalidReason(libErr error, accepts func(text string) bool, known ...string) string {
	if libErr != nil && slices.Contains(known, libErr.Error()) {
		return libErr.Error()
	}
	d := l.data()
	p := d.parse()
	switch {
	case p.err != nil:
		return p.err.reason()
	case p.ambiguous():
		return ""
	}

	for _, pt := range p.parts {
		if pt.kind != partParam || pt.bare || !accepts(d.text[:pt.whole.start]+d.text[pt.whole.end:]) {
			continue
		}
		name, _, _ := strings.Cut(d.text[pt.whole.start:pt.whole.end], "=")
		reason := "invalid param {" + strings.TrimSpace(name) + "}"
		if pathErr, ok := errors.AsType[*fs.PathError](libErr); ok {
			reason += ": " + pathErr.Err.Error() // Not all of it, which has the path.
		}
		return reason
	}
	return ""
}

// Kind returns the kind of location, as KindOf does.
func (l Loc) Kind() Kind {
	return KindOf(l.data().text)
}

// IsURL returns true if the grammar of l's driver reads l as a URL. The rest of it can be
// invalid, but not its start: for MySQL, "MYSQL://h/d" isn't a URL. IsURL returns false if
// l starts with a placeholder.
func (l Loc) IsURL() bool {
	p := l.data().parse()
	if p.prefix > 0 {
		return false
	}
	// Any text of a driver that has only URLs is syntaxURL.
	return p.syntax == syntaxPostgresURL || p.isURL() && p.authority.start > 0
}

// Scheme returns l's URL scheme if sq knows it, as the function Scheme does.
func (l Loc) Scheme() string {
	return Scheme(l.data().text)
}

// Filename returns the final component of the file or URL path. It returns an error
// if l is a SQL database's location. The error doesn't show a secret.
func (l Loc) Filename() (string, error) {
	text := l.data().text
	if IsSQL(text) {
		return "", errz.Errorf("location is not a file: %s", l)
	}

	fields, err := ParseFields(text)
	if err != nil {
		return "", err
	}
	return fields.Name + fields.Ext, nil
}

// Ambiguous returns true if sq can't tell which part of the location is the
// password, or if there's a login or a "=" in a part that an error can quote. Then
// don't quote any of it, such as in a driver's error. For example, the password has
// an unescaped '/', '?' or '#', "@host" is missing, or a Postgres URL has
// "?dbname=postgres://user:password@host/db".
func (l Loc) Ambiguous() bool {
	return l.data().parse().ambiguous()
}

// String returns the location for errors and logs. It's the same as Display, except that
// an HTTP URL, other than ClickHouse's, retains at most its scheme, host and port, because
// its path and query can carry credentials.
func (l Loc) String() string {
	d := l.data()
	p := d.parse()
	if p.syntax == syntaxHTTP && !p.masked() {
		return d.maskText(httpz.RedactURLString(d.text))
	}
	return d.maskText(p.display(d.text))
}

// maskText masks d.mask's values in text.
func (d locData) maskText(text string) string {
	if d.mask == nil || len(d.mask.values) == 0 {
		return text
	}
	s := &secret.Scrubber{}
	s.Add(d.mask.values...)
	return s.Scrub(text)
}

// Format implements fmt.Formatter. Every verb formats the result of String.
func (l Loc) Format(state fmt.State, verb rune) {
	_, _ = fmt.Fprintf(state, fmt.FormatString(state, verb), l.String())
}

// LogValue implements slog.LogValuer. It returns the result of String.
func (l Loc) LogValue() slog.Value {
	return slog.StringValue(l.String())
}

// Display returns the location to show to the user, with each secret masked as
// "xxxxx". If any part of l could be the password, that's the whole location.
//
// A URL scheme that sq knows is still shown then. The value of a param is shown only if
// ClassifyParam says that it's safe and there's no login or "=" in it, and all that follows a
// placeholder at the start is masked. For a file, that's only if there's an "@" in it, and it
// doesn't start with a slash. In the HTTP URL of a file, the username, the value of every param, and
// the fragment are masked.
//
// If l has no driver type, and its scheme doesn't say which it is, all of l is masked if it looks
// like a connection string that has a password or a login, or if it's a URL with a login.
//
// A placeholder isn't a secret, so it's kept, except where a secret is part placeholder
// and part literal text. If l is resolved, text shaped like a placeholder is masked like any
// other secret.
func (l Loc) Display() string {
	d := l.data()
	return d.maskText(d.parse().display(d.text))
}

// Short returns a short form of the location: the base name of a file, such as
// data.xlsx, without any params, or user@host[:port]/db for a database URL, which leaves out the
// password. For Databricks it's host/catalog[.schema], and for BigQuery it's
// project/dataset. For the HTTP URL of a file that has no path, it's the host. Any other form, such
// as a keyword connection string, isn't shortened, only masked. If Display masks all of l, so does
// Short.
func (l Loc) Short() string {
	d := l.data()
	return d.maskText(d.parse().short(d.text))
}

// Stripped returns the location with each secret removed instead of masked, for
// example as a shell completion candidate. It's empty if Display masks all of l. A
// placeholder that's a whole secret is kept, unless l is resolved: then text shaped
// like one is removed like any other secret.
//
// It removes what Display masks, which can be more than a secret: for Postgres,
// "host=db;user=alice" gives an empty host, because pgx reads all of it as the host. It's also
// empty if Display masks all that follows a placeholder at the start, as in "${env:BASE}/x", if it
// masks part of a file's path, or if it would mask all of the result.
func (l Loc) Stripped() string {
	d := l.data()
	return d.parse().stripped(d.text)
}

// Reveal returns the raw text, including any secret. Use it only where the text
// itself is needed, such as to connect or to write sq.yml. A lint rule in
// .golangci.yml lists the files that may call it.
func (l Loc) Reveal() string {
	return l.data().text
}

// MarshalText implements encoding.TextMarshaler. It returns an error unless
// MarshalAs chose the text, so that a Loc isn't encoded by accident, either raw
// or redacted.
func (l Loc) MarshalText() ([]byte, error) {
	d := l.data()
	if !d.marshalChosen {
		return nil, errz.New("location: no text was chosen to encode it as")
	}
	return []byte(d.marshalText), nil
}

// MarshalAs returns a copy of l that is encoded as text, for example l.Display().
func (l Loc) MarshalAs(text string) Loc {
	d := l.data()
	d.marshalText, d.marshalChosen = text, true
	return newLoc(d)
}
