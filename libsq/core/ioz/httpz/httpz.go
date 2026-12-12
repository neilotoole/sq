// Package httpz provides functionality supplemental to stdlib http.
// Indeed, some of the functions are copied verbatim from stdlib.
// The jumping-off point is httpz.NewClient.
//
// Design note: this package contains generally fairly straightforward HTTP
// functionality, but the Opt / TripFunc  config mechanism is a bit
// experimental. And probably tries to be a bit too clever. It may change.
//
// And one last thing: remember kids, ALWAYS close your response bodies.
package httpz

import (
	"bufio"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/textproto"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// NewDefaultClient invokes NewClient with default settings.
func NewDefaultClient() *http.Client {
	return NewClient(
		OptInsecureSkipVerify(false),
		DefaultUserAgent,
		DefaultHeaderTimeout,
	)
}

// NewClient returns a new HTTP client configured with opts.
func NewClient(opts ...Opt) *http.Client {
	c := *http.DefaultClient
	c.Timeout = 0
	tr := baseTransport(&c)

	DefaultTLSVersion.apply(tr)
	for _, opt := range opts {
		opt.apply(tr)
	}

	c.Transport = tr
	// Apply the round trip functions in reverse order.
	for _, opt := range slices.Backward(opts) {
		if tf, ok := opt.(TripFunc); ok {
			c.Transport = RoundTrip(c.Transport, tf)
		}
	}
	c.Transport = RoundTrip(c.Transport, contextCause())
	return &c
}

// baseTransport returns a clone of c's transport, or a clone of
// http.DefaultTransport if c has none (as is the case for http.DefaultClient).
func baseTransport(c *http.Client) *http.Transport {
	if c.Transport == nil {
		return http.DefaultTransport.(*http.Transport).Clone()
	}
	return c.Transport.(*http.Transport).Clone()
}

var _ Opt = (*TripFunc)(nil)

// TripFunc is a function that implements http.RoundTripper.
// It is commonly used with RoundTrip to decorate an existing http.RoundTripper.
type TripFunc func(next http.RoundTripper, req *http.Request) (*http.Response, error)

func (tf TripFunc) apply(*http.Transport) {}

// RoundTrip adapts a TripFunc to http.RoundTripper.
func RoundTrip(next http.RoundTripper, fn TripFunc) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return fn(next, req)
	})
}

// NopTripFunc is a TripFunc that does nothing.
func NopTripFunc(next http.RoundTripper, req *http.Request) (*http.Response, error) {
	return next.RoundTrip(req)
}

// roundTripFunc is an adapter to allow use of functions as http.RoundTripper.
// It works with TripFunc and RoundTrip.
type roundTripFunc func(*http.Request) (*http.Response, error)

// RoundTrip implements http.RoundTripper.
func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// redactMask replaces a secret in the output of RedactURL.
const redactMask = "xxxxx"

// RedactURL returns u as a string for logging, keeping only its scheme,
// host and port, as in "https://example.com:8443". The userinfo, path,
// query and fragment are dropped, since any of them can carry a
// credential: a password or token in the userinfo, a token in the path,
// or a presigned URL's signature in the query.
//
// If u holds an "@" outside its userinfo, or is opaque, RedactURL keeps
// only the scheme, as in "https://xxxxx". A password holding "/", "?" or
// "#" ends the authority early, so its "@" lands in the path, query or
// fragment, and the parser takes part of the password, or the username,
// for the host and port: "https://alice:1234#pw@example.com" parses as
// host "alice", port "1234".
//
// See: https://github.com/neilotoole/sq/issues/1561.
func RedactURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	if u.Opaque != "" || u.Host == "" ||
		strings.Contains(u.Path+u.RawPath+u.RawQuery+u.Fragment+u.RawFragment, "@") {
		if u.Scheme == "" {
			return redactMask
		}
		return u.Scheme + "://" + redactMask
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host}).String()
}

// RedactURLString is like RedactURL, but for a URL string. If s doesn't
// parse as a URL, it returns "xxxxx".
func RedactURLString(s string) string {
	u, err := url.Parse(s)
	if err != nil {
		return redactMask
	}
	return RedactURL(u)
}

// RedactURLError masks the URL of err if err is a *url.Error, such as
// net/http returns for a failed request, and returns err. That error
// masks a password itself, but keeps the rest of the URL. It also
// replaces a cause that quotes a URL: a parse error's cause, which can
// quote part of the URL, as in `invalid port ":S3CRET" after host`, and
// net/http's error for a redirect whose Location header doesn't parse,
// which quotes the whole header.
//
// RedactURLError changes the *url.Error in place, so call it on the
// error as net/http or net/url returns it, before anything wraps it: a
// wrapper such as fmt.Errorf's has already formatted the URL into its
// own message.
//
// See: https://github.com/neilotoole/sq/issues/1561.
func RedactURLError(err error) error {
	ue, ok := err.(*url.Error) //nolint:errorlint // Only an unwrapped error can be fixed in place.
	if !ok || ue == nil {
		return err
	}
	ue.URL = RedactURLString(ue.URL)
	switch {
	case ue.Op == "parse":
		ue.Err = errz.New("invalid URL")
	case ue.Err != nil && strings.HasPrefix(ue.Err.Error(), "failed to parse Location header"):
		ue.Err = errz.New("invalid redirect location")
	}
	return err
}

// ResponseLogValue implements slog.LogValuer for http.Response.
func ResponseLogValue(resp *http.Response) slog.Value {
	if resp == nil {
		return slog.Value{}
	}

	var attrs []slog.Attr
	if resp.Request != nil {
		attrs = append(attrs, slog.String("method", resp.Request.Method))
		if resp.Request.URL != nil {
			attrs = append(attrs, slog.String("url", RedactURL(resp.Request.URL)))
		}
	}
	attrs = append(attrs,
		slog.String("proto", resp.Proto),
		slog.String("status", resp.Status))

	if hAttrs := headerLogAttrs(resp.Header); len(hAttrs) > 0 {
		attrs = append(attrs, slog.Any("headers", slog.GroupValue(hAttrs...)))
	}

	return slog.GroupValue(attrs...)
}

// sensitiveHeaders are header names whose values are redacted in log output, to
// avoid leaking credentials into logs.
var sensitiveHeaders = map[string]bool{
	"Authorization":       true,
	"Proxy-Authorization": true,
	"Cookie":              true,
	"Set-Cookie":          true,
	"Www-Authenticate":    true,
	"Proxy-Authenticate":  true,
}

// urlHeaders are header names whose values are URLs, which are logged via
// RedactURLString: a redirect's Location, for example, can be a presigned
// URL (gh1561).
var urlHeaders = map[string]bool{
	"Location":         true,
	"Content-Location": true,
	"Referer":          true,
}

// headerLogAttrs returns slog attrs for h. Credential-bearing headers (see
// sensitiveHeaders) are redacted, and URL-valued headers (see urlHeaders)
// are logged via RedactURLString; a single-value header is logged as a plain
// string, and a multi-value header logs all of its values.
func headerLogAttrs(h http.Header) []slog.Attr {
	var attrs []slog.Attr
	for k := range h {
		if sensitiveHeaders[http.CanonicalHeaderKey(k)] {
			attrs = append(attrs, slog.String(k, stringz.Redacted))
			continue
		}
		if urlHeaders[http.CanonicalHeaderKey(k)] {
			vals := slices.Clone(h.Values(k))
			for i := range vals {
				vals[i] = RedactURLString(vals[i])
			}
			if len(vals) == 1 {
				attrs = append(attrs, slog.String(k, vals[0]))
			} else {
				attrs = append(attrs, slog.Any(k, vals))
			}
			continue
		}

		vals := h.Values(k)
		if len(vals) == 1 {
			attrs = append(attrs, slog.String(k, vals[0]))
			continue
		}

		attrs = append(attrs, slog.Any(k, vals))
	}
	return attrs
}

// RequestLogValue implements slog.LogValuer for http.Request.
func RequestLogValue(req *http.Request) slog.Value {
	if req == nil {
		return slog.Value{}
	}

	var p string
	if req.URL != nil {
		p = req.URL.Path
		if p == "" {
			p = req.URL.RawPath
		}
	}

	attrs := []slog.Attr{
		slog.String("method", req.Method),
		slog.String("path", p),
	}

	if req.Proto != "" {
		attrs = append(attrs, slog.String("proto", req.Proto))
	}
	if req.Host != "" {
		attrs = append(attrs, slog.String("host", req.Host))
	}

	attrs = append(attrs, headerLogAttrs(req.Header)...)

	return slog.GroupValue(attrs...)
}

// Filename returns the filename to use for a download.
// It first checks the Content-Disposition header, and if that's
// not present, it uses the last path segment of the URL. The
// filename is sanitized.
// It's possible that the returned value will be empty string; the
// caller should handle that situation themselves.
func Filename(resp *http.Response) string {
	var filename string
	if resp == nil || resp.Header == nil {
		return ""
	}
	dispHeader := resp.Header.Get("Content-Disposition")
	if dispHeader != "" {
		if _, params, err := mime.ParseMediaType(dispHeader); err == nil {
			filename = params["filename"]
		}
	}

	if filename == "" {
		if resp.Request == nil || resp.Request.URL == nil {
			return ""
		}
		filename = path.Base(resp.Request.URL.Path)
	} else {
		filename = filepath.Base(filename)
	}

	return stringz.SanitizeFilename(filename)
}

// ReadResponseHeader is a fork of http.ReadResponse that reads only the
// header from r (associating it with request req) and not the body. Note that
// resp.Body will be nil, and that the resp object is borked for general use.
func ReadResponseHeader(r *bufio.Reader, req *http.Request) (resp *http.Response, err error) {
	tp := textproto.NewReader(r)
	resp = &http.Response{Request: req}

	// Parse the first line of the response.
	line, err := tp.ReadLine()
	if err != nil {
		if err == io.EOF { //nolint:errorlint
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	proto, status, ok := strings.Cut(line, " ")
	if !ok {
		return nil, badStringError("malformed HTTP response", line)
	}
	resp.Proto = proto
	resp.Status = strings.TrimLeft(status, " ")

	statusCode, _, _ := strings.Cut(resp.Status, " ")
	if len(statusCode) != 3 {
		return nil, badStringError("malformed HTTP status code", statusCode)
	}
	resp.StatusCode, err = strconv.Atoi(statusCode)
	if err != nil || resp.StatusCode < 0 {
		return nil, badStringError("malformed HTTP status code", statusCode)
	}
	if resp.ProtoMajor, resp.ProtoMinor, ok = http.ParseHTTPVersion(resp.Proto); !ok {
		return nil, badStringError("malformed HTTP version", resp.Proto)
	}

	// Parse the response headers.
	mimeHeader, err := tp.ReadMIMEHeader()
	if err != nil {
		if err == io.EOF { //nolint:errorlint
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	resp.Header = http.Header(mimeHeader)

	fixPragmaCacheControl(resp.Header)

	return resp, nil
}

// RFC 7234, section 5.4: Should treat
//
//	Pragma: no-cache
//
// like
//
//	Cache-Control: no-cache
func fixPragmaCacheControl(header http.Header) {
	if hp, ok := header["Pragma"]; ok && len(hp) > 0 && hp[0] == "no-cache" {
		if _, presentcc := header["Cache-Control"]; !presentcc {
			header["Cache-Control"] = []string{"no-cache"}
		}
	}
}

func badStringError(what, val string) error { return fmt.Errorf("%s %q", what, val) }

// StatusText is like http.StatusText, but also includes the code, e.g. "200 OK".
func StatusText(code int) string {
	return strconv.Itoa(code) + " " + http.StatusText(code)
}
