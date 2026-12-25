package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"maps"
	"mime"
	"net"
	"net/http"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// A verification can fetch several resources concurrently. Share the client
// and serialize retry messages to the command's stderr.
type siteReader struct {
	client *http.Client
	log    *log.Logger
	base   string
}

func newSiteReader(base string, stderr io.Writer) *siteReader {
	return &siteReader{
		base: base,
		client: &http.Client{
			Timeout: 25 * time.Second,
			// Inspect the root redirect and reject redirects on JSON resources.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		log: log.New(stderr, "", 0),
	}
}

func (s *siteReader) get(ctx context.Context, name string, allowMissing bool) ([]byte, error) {
	return s.getPath(ctx, publicSchema+name, allowMissing)
}

// Both forms of the schema root return a redirect. All other paths must serve JSON.
func (s *siteReader) getPath(ctx context.Context, path string, allowMissing bool) ([]byte, error) {
	delays := [...]time.Duration{time.Second, 3 * time.Second}
	for attempt := 0; ; attempt++ {
		data, retry, err := s.readOnce(ctx, path, allowMissing)
		if !retry || attempt == len(delays) || ctx.Err() != nil {
			return data, err
		}
		s.log.Printf("%v, retrying in %s", err, delays[attempt])
		select {
		case <-ctx.Done():
			return nil, errz.Err(ctx.Err())
		case <-time.After(delays[attempt]):
		}
	}
}

func transientNetworkError(err error) bool {
	if e, ok := errors.AsType[net.Error](err); ok && e.Timeout() {
		return true
	}
	if dns, ok := errors.AsType[*net.DNSError](err); ok && dns.IsTemporary {
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EPIPE)
}

// Close the response before sleeping. Only transport failures and selected
// server errors are retryable. A wrong header or body is a verification failure.
func (s *siteReader) readOnce(ctx context.Context, path string, allowMissing bool) ([]byte, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+path, nil)
	if err != nil {
		return nil, false, errz.Err(err)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, transientNetworkError(err), errz.Wrap(err, req.URL.Path)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return nil, true, errz.Errorf("%s: %s", req.URL.Path, resp.Status)
	}
	if path == schemaRoot || path == publicSchema {
		want := s.base + "/docs/jsonschema/"
		dest, locErr := resp.Location()
		if resp.StatusCode != http.StatusFound || locErr != nil || dest.String() != want {
			return nil, false, errz.Errorf("%s: expected 302 to %s, got %s with Location %q",
				path, want, resp.Status, resp.Header.Get("Location"))
		}
		return nil, false, checkCacheControl(path, resp.Header)
	}
	if resp.StatusCode != http.StatusOK {
		if allowMissing && resp.StatusCode == http.StatusNotFound {
			return nil, false, nil
		}
		return nil, false, errz.Errorf("%s: %s", path, resp.Status)
	}
	if err = checkResponse(path, resp.Header); err != nil {
		return nil, false, err
	}
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, transientNetworkError(err), errz.Wrap(err, path)
	}
	if len(data) == 0 || len(data) > limit {
		return nil, false, errz.Errorf("invalid size for %s", path)
	}
	return data, false, nil
}

func checkResponse(name string, h http.Header) error {
	want := "application/json"
	if strings.HasSuffix(name, ".schema.json") {
		want = "application/schema+json"
	}
	mt, _, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil || mt != want {
		return errz.Errorf("%s: expected %s, got %q", name, want, h.Get("Content-Type"))
	}
	if h.Get("Access-Control-Allow-Origin") != "*" {
		return errz.Errorf("%s: missing public CORS header", name)
	}
	return checkCacheControl(name, h)
}

func checkCacheControl(name string, h http.Header) error {
	var public, zero, revalidate bool
	cc := strings.Join(h.Values("Cache-Control"), ",")
	if cc == "" {
		return errz.Errorf("%s: missing Cache-Control", name)
	}
	for _, directive := range strings.Split(strings.ToLower(cc), ",") {
		switch strings.TrimSpace(directive) {
		case "public":
			public = true
		case "max-age=0":
			zero = true
		case "must-revalidate":
			revalidate = true
		default:
			return errz.Errorf("%s: unexpected Cache-Control %q", name, cc)
		}
	}
	if !public || !zero || !revalidate {
		return errz.Errorf("%s: missing revalidation policy in %q", name, cc)
	}
	return nil
}

// A 404 is expected on the very first upload only. A second independent
// resource and the complete release history must agree before bootstrapping.
func (p *sitePlan) preserve(ctx context.Context, site *siteReader) error {
	// Master can acquire a development collection between an initial failure
	// and a retry. Only the release history determines bootstrap eligibility.
	initial := len(p.Revisions) == 1 && p.Revisions[p.aliases["latest"]].Introduced == p.latest
	live, err := site.get(ctx, manifestFile, initial)
	if err != nil {
		return err
	}
	if live == nil {
		cat, catErr := site.get(ctx, "latest/"+catalogFile, true)
		if catErr != nil {
			return catErr
		}
		if cat != nil {
			return errz.New("missing live inventory for an existing site")
		}
		return nil
	}
	m, err := decodeManifest(live)
	if err != nil {
		return err
	}
	if len(m.Revisions) == 0 {
		return errz.New("empty live schema inventory")
	}
	for rev, rec := range m.Revisions {
		if p.Revisions[rev] != rec {
			return errz.Errorf("deployment would drop or change %s", rev)
		}
	}
	return nil
}

func (p *sitePlan) verify(ctx context.Context, site *siteReader, nightly bool) error {
	expected, err := p.resources()
	if err != nil {
		return err
	}
	for alias, rev := range p.aliases {
		for name, data := range p.trees[rev] {
			if name != revisionFile {
				expected[alias+"/"+name] = data
			}
		}
	}
	if nightly {
		deleteDev := func(name string, _ []byte) bool { return strings.HasPrefix(name, "dev/") }
		maps.DeleteFunc(expected, deleteDev)
		if err = p.checkDev(ctx, site); err != nil {
			return err
		}
	}
	parent := ctx
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(6)
	for _, name := range slices.Sorted(maps.Keys(expected)) {
		if ctx.Err() != nil {
			break
		}
		g.Go(func() error {
			data, readErr := site.get(ctx, name, false)
			if readErr != nil {
				return readErr
			}
			if !bytes.Equal(data, expected[name]) {
				return errz.Errorf("response differs from release history: %s", name)
			}
			return nil
		})
	}
	if err = g.Wait(); err != nil {
		return errz.Err(err)
	}
	if err = parent.Err(); err != nil {
		return errz.Err(err)
	}
	// Nightly runs from master before the first deployment of the redirect.
	// Enable this check there once the redirect is live (#2083).
	if nightly {
		return nil
	}
	for _, path := range []string{schemaRoot, publicSchema} {
		if _, err = site.getPath(parent, path, false); err != nil {
			return err
		}
	}
	return nil
}

// Between deployments master may move. Validate the served snapshot against
// its own catalog, then report drift separately from broken links.
func (p *sitePlan) checkDev(ctx context.Context, site *siteReader) error {
	cat, err := site.get(ctx, "dev/"+catalogFile, true)
	if err != nil {
		return err
	}
	if cat == nil {
		if len(p.Revisions) > 1 || p.trees["dev"] != nil || p.aliases["dev"] != "" {
			return errz.New("missing development catalog")
		}
		return nil
	}
	var list catalog
	if json.Unmarshal(cat, &list) != nil || len(list.Schemas) == 0 {
		return errz.New("invalid development catalog")
	}
	first := strings.TrimPrefix(list.Schemas[0].URL, production+publicSchema)
	rev, _, _ := strings.Cut(first, "/")
	if rev != "dev" && !revisionPattern.MatchString(rev) {
		return errz.New("invalid development revision")
	}
	names, err := siteCatalog(cat, rev)
	if err != nil {
		return err
	}
	dev := collection{catalogFile: cat, revisionFile: []byte(rev + "\n")}
	for _, name := range names {
		data, readErr := site.get(ctx, "dev/"+name, false)
		if readErr != nil {
			return readErr
		}
		dev[name] = data
	}
	if err = checkCatalog(dev, rev); err != nil {
		return err
	}
	if rev != "dev" && !p.trees[rev].equal(dev) {
		return errz.Errorf("development alias disagrees with %s", rev)
	}
	current := p.trees["dev"]
	if alias := p.aliases["dev"]; alias != "" {
		current = p.trees[alias]
	}
	if !current.equal(dev) {
		site.log.Print("development schemas differ from master since the last deployment")
	}
	return nil
}
