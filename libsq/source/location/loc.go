package location

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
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

	// marshalText is the text that MarshalAs chose, if marshalChosen.
	marshalText string

	resolved      bool
	marshalChosen bool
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

// Type returns the driver type, which can be drivertype.None.
func (l Loc) Type() drivertype.Type {
	return l.data().typ
}

// WithType returns a Loc of type typ with l's text, resolved if l is. It doesn't
// keep the text that MarshalAs chose.
func (l Loc) WithType(typ drivertype.Type) Loc {
	d := l.data()
	return newLoc(locData{typ: typ, text: d.text, resolved: d.resolved})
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
	return strings.TrimSpace(l.Reveal()) == ""
}

// Equal returns true if l and other have the same text. Nothing else is
// compared.
func (l Loc) Equal(other Loc) bool {
	return l.Reveal() == other.Reveal()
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

// Kind returns the kind of location, as TypeOf does.
func (l Loc) Kind() Type {
	return TypeOf(l.Reveal())
}

// Scheme returns l's URL scheme if sq knows it, as the function Scheme does.
func (l Loc) Scheme() string {
	return Scheme(l.Reveal())
}

// Filename returns the final component of the file or URL path, as the function
// Filename does. The error doesn't show a secret.
func (l Loc) Filename() (string, error) {
	text := l.Reveal()
	if IsSQL(text) {
		// The function's error would treat resolved text as a template.
		return "", errz.Errorf("location is not a file: %s", l)
	}
	return Filename(text)
}

// Ambiguous returns true if l's apparent host:port could be user:password, as
// HasAmbiguousUserinfo does.
func (l Loc) Ambiguous() bool {
	return HasAmbiguousUserinfo(l.Reveal())
}

// String returns the location for errors and logs, as RedactForDiagnostics does.
func (l Loc) String() string {
	d := l.data()
	return RedactForDiagnostics(d.text, d.resolved)
}

// Format implements fmt.Formatter. Every verb formats the result of String.
func (l Loc) Format(state fmt.State, verb rune) {
	_, _ = fmt.Fprintf(state, fmt.FormatString(state, verb), l.String())
}

// LogValue implements slog.LogValuer. It returns the result of String.
func (l Loc) LogValue() slog.Value {
	return slog.StringValue(l.String())
}

// Display returns the location to show to the user, with secrets masked, as
// Redact does, or as RedactLiteral does if l is resolved.
func (l Loc) Display() string {
	d := l.data()
	if d.resolved {
		return RedactLiteral(d.text)
	}
	return Redact(d.text)
}

// Short returns a short form of the location, as ShortForDriver does.
func (l Loc) Short() string {
	d := l.data()
	return ShortForDriver(d.text, d.typ, d.resolved)
}

// Stripped returns the location with its secrets removed, as StripSecrets does.
// If l is resolved, text shaped like a placeholder is removed like any other
// secret.
func (l Loc) Stripped() string {
	d := l.data()
	if d.resolved {
		return stripSecretsRaw(d.text, nil)
	}
	return StripSecrets(d.text)
}

// Reveal returns the raw text, including any secret. Use it only where the text
// itself is needed, such as to connect or to write sq.yml.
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
