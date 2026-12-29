package loccorpus

import (
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

// CheckFile checks what sq shows of text, which is resolved, and is the location of a database
// file. Arg start is the text up to the end of the path, and query is what follows the "?", without
// the fragment, both as the driver reads them. CheckFile checks that sq finds the same path and
// params, and that it doesn't show the value of a param, unless it's safe.
func CheckFile(t *testing.T, typ drivertype.Type, text, start, query string) {
	t.Helper()
	loc := location.ParseLiteral(typ, text)
	require.NoError(t, loc.Err(), "%q", text)
	display := loc.Display()

	params := newFileParams(typ, query)
	oddName := false
	for _, param := range params {
		oddName = oddName || param.oddName()
		secret := param.secret()
		if len(secret) < 4 || strings.Index(text, secret) != strings.LastIndex(text, secret) {
			continue // The same text can be in a part that's shown.
		}
		for _, got := range []string{display, loc.String(), loc.Short(), loc.Stripped()} {
			require.NotContains(t, strings.ReplaceAll(got, "xxxxx", "\x00"), secret, "%q", text)
		}
	}

	if (display == "xxxxx" || strings.HasSuffix(display, "://xxxxx")) && display != text {
		// Part of a password could be in any part of it.
		login := strings.Contains(start, ":") && (strings.Contains(text, "@") || strings.Contains(text, "%40"))
		require.True(t, oddName || login || passwordField.MatchString(start), "%q", text)
		return
	}

	gotStart, gotQuery, _ := strings.Cut(display, "?")
	if !strings.Contains(start, "@") { // Otherwise, there can be a password in the path.
		require.Equal(t, start, gotStart, "%q", text)
	}
	gotQuery, _, _ = strings.Cut(gotQuery, "#")
	got := newFileParams(typ, gotQuery)
	require.Len(t, got, len(params), "%q is shown as %q", text, display)
	for i, param := range params {
		require.True(t, param.isShownAs(got[i].text), "%q in %q is shown as %q", param.text, text, got[i].text)
	}
}

// fileParam is a param of a database file.
type fileParam struct {
	text       string
	key, value string // not decoded
	name       string // key, decoded
	class      location.ParamClass
	hasValue   bool // It's false for a param that the driver ignores, because it's malformed.
}

func newFileParams(typ drivertype.Type, query string) []fileParam {
	if query == "" {
		return nil
	}
	var params []fileParam
	for text := range strings.SplitSeq(query, "&") {
		p := fileParam{text: text}
		p.key, p.value, p.hasValue = strings.Cut(text, "=")
		var err error
		p.name, err = url.QueryUnescape(p.key)
		p.class = location.ClassifyParam(typ, p.name)
		if err == nil {
			_, err = url.QueryUnescape(p.value)
		}
		if err != nil || strings.Contains(text, ";") {
			p.hasValue, p.class = false, location.ParamUnlisted
		}
		params = append(params, p)
	}
	return params
}

var (
	paramName     = regexp.MustCompile(`^[0-9A-Za-z_.-]*$`)
	passwordField = regexp.MustCompile(`(?i)(?:password|pwd)\s*=`)
)

// oddName returns true if p's name can be part of a password, so that all of the location is
// masked.
func (p fileParam) oddName() bool {
	return p.hasValue && p.class == location.ParamUnlisted && !paramName.MatchString(p.name)
}

// secret returns the text of p that isn't shown, or "" if all of it can be.
func (p fileParam) secret() string {
	switch {
	case p.class == location.ParamSafe, p.class == location.ParamSecret && !p.hasValue:
		return ""
	case p.hasValue:
		return strings.TrimSpace(p.value)
	default:
		return strings.TrimSpace(p.text)
	}
}

// isShownAs returns true if p can be shown as text.
func (p fileParam) isShownAs(text string) bool {
	if text == p.text && p.secret() == "" {
		return true
	}
	if !p.hasValue {
		return text == "xxxxx"
	}
	value, ok := strings.CutPrefix(text, p.key+"=")
	return ok && strings.Contains(value, "xxxxx") // A safe one can have a login in it.
}
