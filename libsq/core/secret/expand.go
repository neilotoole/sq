package secret

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// Expand walks ${scheme:path} placeholders in template, resolves each via
// the registered Resolver, and returns the substituted string.
//
// Substitution is non-recursive: resolved values are never re-scanned.
// $$ in template is unescaped to a single $.
//
// When template parses as a URL, resolved values that land inside the URL
// userinfo are URL-encoded so characters like '@', ':', '/', '?' and '#'
// don't break URL parsing in downstream consumers. Resolved values in
// other positions (host, path, opaque whole-DSN) are spliced raw.
//
// On a resolver error or unknown scheme, Expand returns the underlying
// error wrapped with context.
func (r *Registry) Expand(ctx context.Context, template string) (string, error) {
	text, _, err := r.ExpandValues(ctx, template)
	return text, err
}

// ExpandValues is like Expand, and also returns the value of each placeholder, in order.
func (r *Registry) ExpandValues(ctx context.Context, template string) (text string, values []string, err error) {
	placeholders, err := findPlaceholders(template)
	if err != nil {
		return "", nil, err
	}
	if len(placeholders) == 0 {
		return unescapeDollar(template), nil, nil
	}

	values = make([]string, len(placeholders))
	for i, p := range placeholders {
		v, err := r.ResolveScheme(ctx, p.scheme, p.path)
		if err != nil {
			// For the sq-owned keyring scheme, the fix is always to
			// (re-)set the value at that path. Surface the exact
			// command so the user doesn't have to guess.
			if errors.Is(err, ErrNotFound) && p.scheme == "keyring" {
				// Hint must be safely copy-pasteable for any valid keyring
				// path. shellQuoteSingle wraps with POSIX single quotes so
				// $, backticks, $(...), and other shell metacharacters
				// can't expand; "--" stops flag parsing so a "-"-prefixed
				// path isn't read as a flag.
				return "", nil, errz.Wrapf(err,
					"resolve ${%s:%s} (run: sq config keyring create -p -- %s)",
					p.scheme, p.path, shellQuoteSingle(p.path))
			}
			return "", nil, errz.Wrapf(err, "resolve ${%s:%s}", p.scheme, p.path)
		}
		values[i] = v
	}

	userinfoIdx := userinfoPlaceholders(template, placeholders)
	return spliceWithEncoding(template, placeholders, values, userinfoIdx), values, nil
}

// userinfoSentinel is substituted for each placeholder so that
// userinfoPlaceholders can parse the template as a URL. It must be all
// digits so it parses correctly even when a placeholder occupies the URL
// port position (e.g. "postgres://host:${env:PORT}/db"): Go's url.Parse
// rejects non-digit ports, which would otherwise short-circuit detection
// and leak userinfo placeholders past the URL-encoding step.
const userinfoSentinel = "999900000000009999"

// userinfoPlaceholders returns the set of indices (into placeholders)
// whose substitution position lies inside the userinfo component of
// template. Each placeholder is replaced with userinfoSentinel, and the
// position of each replacement is compared with the userinfo's span in
// the resulting URL. The sentinel text itself is never searched for, so
// literal digits in template can't be mistaken for a placeholder. Returns
// an empty map when template does not parse as a URL or has no userinfo.
func userinfoPlaceholders(template string, placeholders []placeholder) map[int]bool {
	out := make(map[int]bool)
	if len(placeholders) == 0 {
		return out
	}

	var b strings.Builder
	starts := make([]int, len(placeholders))
	pos := 0
	for i, p := range placeholders {
		b.WriteString(template[pos:p.start])
		starts[i] = b.Len()
		b.WriteString(userinfoSentinel)
		pos = p.end
	}
	b.WriteString(template[pos:])
	sentinelled := b.String()

	u, err := url.Parse(sentinelled)
	if err != nil || u.User == nil {
		return out
	}

	// url.Parse found userinfo, so there is an authority: it starts after
	// the first "//" and ends at the next '/', '?' or '#'. As in url.Parse,
	// the last '@' in the authority ends the userinfo.
	begin := strings.Index(sentinelled, "//") + len("//")
	authority := sentinelled[begin:]
	if i := strings.IndexAny(authority, "/?#"); i >= 0 {
		authority = authority[:i]
	}
	end := begin + strings.LastIndex(authority, "@")
	for i, start := range starts {
		if start >= begin && start < end {
			out[i] = true
		}
	}
	return out
}

// spliceWithEncoding rebuilds template, URL-encoding placeholders flagged
// in userinfoIdx and splicing others raw.
func spliceWithEncoding(template string, placeholders []placeholder,
	resolved []string, userinfoIdx map[int]bool,
) string {
	var b strings.Builder
	b.Grow(len(template))
	pos := 0
	for i, p := range placeholders {
		b.WriteString(unescapeDollar(template[pos:p.start]))
		if userinfoIdx[i] {
			b.WriteString(urlUserinfoEncode(resolved[i]))
		} else {
			b.WriteString(resolved[i])
		}
		pos = p.end
	}
	b.WriteString(unescapeDollar(template[pos:]))
	return b.String()
}

// urlUserinfoEncode percent-encodes s for use inside URL userinfo. It
// routes via url.UserPassword which performs the correct encoding for
// the password component, then trims the wrapping that url.URL.String
// adds.
func urlUserinfoEncode(s string) string {
	u := &url.URL{User: url.UserPassword("", s)}
	out := u.String()
	out = strings.TrimPrefix(out, "//:")
	out = strings.TrimSuffix(out, "@")
	return out
}

// unescapeDollar replaces every $$ with $. It is only called on segments
// known to contain no placeholders.
func unescapeDollar(s string) string {
	if !strings.Contains(s, "$$") {
		return s
	}
	return strings.ReplaceAll(s, "$$", "$")
}

// shellQuoteSingle wraps s in POSIX single quotes. Embedded single
// quotes are split out via close-quote, backslash-escaped quote,
// reopen-quote — the standard POSIX idiom for embedding a single quote
// inside a single-quoted word. A single-quoted shell word has no
// metacharacter interpretation at all under bash/zsh/dash, so the result
// survives arbitrary bytes (including $, backticks, newlines, backslashes).
// Used to build copy-pasteable command suggestions in error messages.
func shellQuoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
