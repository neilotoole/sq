package rqlite

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/source"
)

// fetchServerVersion reads the version header from the node named by src.
// The header can be present even on an unauthorized response.
func fetchServerVersion(ctx context.Context, src *source.Source) (string, error) {
	loc, _, err := locationWithDefaultPort(src.Location.Reveal())
	if err != nil {
		return "", err
	}
	dsn, opts, err := dsnFromLocation(loc)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return "", errz.Err(stripURLError(err))
	}
	req, err := statusRequest(ctx, u, u.Scheme)
	if err != nil {
		return "", err
	}

	client := &http.Client{
		Timeout:   probeTimeout(loc, src.Options),
		Transport: newTransport(opts.insecure),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if opts.insecure {
		defer client.CloseIdleConnections()
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", errz.Err(err)
	}
	defer func() { _ = resp.Body.Close() }()
	return strings.TrimSpace(resp.Header.Get("X-Rqlite-Version")), nil
}
