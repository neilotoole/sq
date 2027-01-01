package secret

import (
	"cmp"
	"encoding/json"
	"iter"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/neilotoole/sq/libsq/core/stringz"
)

// minAnywhereLen is the length, in runes, from which a value is masked anywhere
// in text. A shorter value is masked only as a whole word.
const minAnywhereLen = 8

// Scrubber masks secret values in text. The zero value is ready to use, and a nil
// Scrubber changes nothing. It's safe for concurrent use.
type Scrubber struct {
	// forms maps each form of each value to whether it's masked only as a whole word.
	forms map[string]bool
	mu    sync.RWMutex
}

// Add registers values to mask, along with their quoted and URL-encoded forms.
// Spaces are trimmed from the ends of each value, and empty values are skipped.
func (s *Scrubber) Add(values ...string) {
	if s == nil {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" || v == stringz.Redacted {
			continue
		}

		wordOnly := utf8.RuneCountInString(v) < minAnywhereLen
		if s.forms == nil {
			s.forms = map[string]bool{}
		}
		for _, form := range valueForms(v) {
			// Two values can share a form. If either is masked anywhere, so is the form.
			if old, ok := s.forms[form]; !ok || old {
				s.forms[form] = wordOnly
			}
		}
	}
}

// AddExcept is like Add, but leaves out a value that's in except.
func (s *Scrubber) AddExcept(except []string, values ...string) {
	for _, v := range values {
		if !slices.Contains(except, strings.TrimSpace(v)) {
			s.Add(v)
		}
	}
}

// Scrub returns text with each match of a registered value replaced by "xxxxx".
// Matches that overlap or touch are replaced by a single mask.
func (s *Scrubber) Scrub(text string) string {
	spans := s.spans(text)
	if len(spans) == 0 {
		return text
	}

	var sb strings.Builder
	pos := 0
	for _, sp := range spans {
		sb.WriteString(text[pos:sp.start])
		sb.WriteString(stringz.Redacted)
		pos = sp.end
	}
	sb.WriteString(text[pos:])
	return sb.String()
}

// span is the byte range [start, end) of some text.
type span struct {
	start, end int
}

// spans returns the ranges of text to mask, in order. Matches that overlap or
// touch are merged.
func (s *Scrubber) spans(text string) []span {
	if s == nil {
		return nil
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if len(s.forms) == 0 {
		return nil
	}

	var found []span
	for form, wordOnly := range s.forms {
		for start := range matches(text, form, wordOnly) {
			found = append(found, span{start: start, end: start + len(form)})
		}
	}
	slices.SortFunc(found, func(a, b span) int { return cmp.Compare(a.start, b.start) })

	merged := found[:0]
	for _, sp := range found {
		if n := len(merged); n > 0 && sp.start <= merged[n-1].end {
			merged[n-1].end = max(merged[n-1].end, sp.end)
			continue
		}
		merged = append(merged, sp)
	}
	return merged
}

// HasWord returns true if v is in text as a whole word, by the rule that Scrub
// uses for a short value. It's false if v is empty.
func HasWord(text, v string) bool {
	for range matches(text, v, true) {
		return true
	}
	return false
}

// matches returns the start of each match of form in text, including matches that
// overlap. If wordOnly is true, only whole-word matches are returned. There are no
// matches of an empty form.
func matches(text, form string, wordOnly bool) iter.Seq[int] {
	return func(yield func(int) bool) {
		if form == "" {
			return
		}
		for from := 0; ; {
			i := strings.Index(text[from:], form)
			if i < 0 {
				return
			}
			start := from + i
			from = start + 1
			if wordOnly && !isWholeWord(text, start, start+len(form)) {
				continue
			}
			if !yield(start) {
				return
			}
		}
	}
}

// isWholeWord returns true if text[start:end] doesn't run on into a longer word:
// at an end of the range that's a letter or digit, the neighboring character
// isn't one.
func isWholeWord(text string, start, end int) bool {
	first, _ := utf8.DecodeRuneInString(text[start:end])
	before, _ := utf8.DecodeLastRuneInString(text[:start])
	if isAlnum(first) && isAlnum(before) && !endsWithEscape(text[:start]) {
		return false
	}

	last, _ := utf8.DecodeLastRuneInString(text[start:end])
	after, _ := utf8.DecodeRuneInString(text[end:])
	return !isAlnum(last) || !isAlnum(after)
}

func isAlnum(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// trailingEscape matches a percent-encoding or a Go escape sequence at the end of
// a string. Its last character is part of the escape, not of a word.
var trailingEscape = regexp.MustCompile(
	`(%[0-9A-Fa-f]{2}|\\([abfnrtv]|x[0-9a-f]{2}|u[0-9a-f]{4}|U[0-9a-f]{8}))$`,
)

// maxEscapeLen is the length of the longest escape that trailingEscape matches.
const maxEscapeLen = len(`\U0010ffff`)

func endsWithEscape(s string) bool {
	return trailingEscape.MatchString(s[max(0, len(s)-maxEscapeLen):])
}

// valueForms returns the forms that v can take in text: as it is, quoted, and
// URL-encoded. There are no duplicates.
func valueForms(v string) []string {
	forms := []string{v, unquoted(strconv.Quote(v)), unquoted(strconv.QuoteToASCII(v))}

	var sb strings.Builder
	enc := json.NewEncoder(&sb)
	enc.SetEscapeHTML(false)
	// Encoding a string to a strings.Builder can't fail.
	_ = enc.Encode(v)
	forms = append(forms, unquoted(strings.TrimSuffix(sb.String(), "\n")))
	// json.Marshal also escapes <, > and &.
	htmlSafe, _ := json.Marshal(v)
	forms = append(forms, unquoted(string(htmlSafe)))

	for _, encoded := range []string{
		url.QueryEscape(v),
		url.PathEscape(v),
		(&url.URL{Path: v}).EscapedPath(), // Like PathEscape, but it keeps each "/".
		strings.TrimPrefix(url.UserPassword("", v).String(), ":"),
		s3Escape(v),
		strings.ReplaceAll(s3Escape(v), "%2F", "/"), // As in the key of an S3 object.
	} {
		forms = append(forms, encoded, lowerHex(encoded))
	}

	slices.Sort(forms)
	return slices.Compact(forms)
}

// s3Escape returns s percent-encoded as in a request to S3, which encodes more than package url does
// in a path, such as a "+".
func s3Escape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// unquoted returns s without its first and last bytes, which are quotes.
func unquoted(s string) string {
	return s[1 : len(s)-1]
}

// lowerHex returns the URL-encoded string s with the hex digits of each
// percent-encoding in lower case.
func lowerHex(s string) string {
	b := []byte(s)
	for i := 0; i+2 < len(b); i++ {
		if b[i] == '%' {
			copy(b[i+1:i+3], strings.ToLower(s[i+1:i+3]))
			i += 2
		}
	}
	return string(b)
}
