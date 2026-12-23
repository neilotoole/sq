package secret

import "strings"

// Ref is an externally-visible parsed ${scheme:path} reference.
type Ref struct {
	Scheme string
	Path   string
}

// ExtractRefs returns every ${scheme:path} reference found in s, in order.
// Returns an error if any placeholder is malformed.
func ExtractRefs(s string) ([]Ref, error) {
	placeholders, err := findPlaceholders(s)
	if err != nil {
		return nil, err
	}
	if len(placeholders) == 0 {
		return nil, nil
	}
	out := make([]Ref, len(placeholders))
	for i, p := range placeholders {
		out[i] = Ref{Scheme: p.scheme, Path: p.path}
	}
	return out, nil
}

// RefSpans returns the byte offsets of every ${scheme:path} reference in s,
// in ExtractRefs order: s[span[0]:span[1]] is the reference's text. Returns
// an error if any placeholder is malformed.
func RefSpans(s string) ([][2]int, error) {
	placeholders, err := findPlaceholders(s)
	if err != nil {
		return nil, err
	}
	if len(placeholders) == 0 {
		return nil, nil
	}
	out := make([][2]int, len(placeholders))
	for i, p := range placeholders {
		out[i] = [2]int{p.start, p.end}
	}
	return out, nil
}

// ReplaceRefs returns s with each ${scheme:path} reference replaced by
// repl(i, ref), where i is the reference's index in ExtractRefs order.
// Replacement happens at each reference's parsed position, so text
// outside the references, including a $$-escaped copy of a reference,
// is copied unchanged. Returns an error if any placeholder is malformed.
func ReplaceRefs(s string, repl func(i int, ref Ref) string) (string, error) {
	placeholders, err := findPlaceholders(s)
	if err != nil {
		return "", err
	}
	if len(placeholders) == 0 {
		return s, nil
	}
	var sb strings.Builder
	pos := 0
	for i, p := range placeholders {
		sb.WriteString(s[pos:p.start])
		sb.WriteString(repl(i, Ref{Scheme: p.scheme, Path: p.path}))
		pos = p.end
	}
	sb.WriteString(s[pos:])
	return sb.String(), nil
}
