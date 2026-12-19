package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/neilotoole/sq/libsq/core/errz"
)

var siteClient = &http.Client{
	Timeout:       25 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Do not follow redirects. Aliases have to resolve in one HTTP request.
func getResource(ctx context.Context, base, name string, allowMissing bool) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+publicSchema+name, nil)
	if err != nil {
		return nil, errz.Err(err)
	}
	resp, err := siteClient.Do(req)
	if err != nil {
		return nil, errz.Err(err)
	}
	defer resp.Body.Close()
	if allowMissing && resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errz.Errorf("%s: %s", name, resp.Status)
	}
	if err = checkResponse(name, resp.Header); err != nil {
		return nil, err
	}
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, errz.Err(err)
	}
	if len(data) == 0 || len(data) > limit {
		return nil, errz.Errorf("invalid size for %s", name)
	}
	return data, nil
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
	var public, zero, revalidate bool
	cc := strings.Join(h.Values("Cache-Control"), ",")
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
func (p *sitePlan) preserve(ctx context.Context, base string) error {
	// Master can acquire a development collection between an initial failure
	// and a retry. Only the release history determines bootstrap eligibility.
	initial := len(p.Revisions) == 1 && p.Revisions[p.aliases["latest"]].Introduced == p.latest
	live, err := getResource(ctx, base, manifestFile, initial)
	if err != nil {
		return err
	}
	if live == nil {
		cat, catErr := getResource(ctx, base, "latest/"+catalogFile, true)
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

func (p *sitePlan) verify(ctx context.Context, base string, nightly bool, log io.Writer) error {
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
		if err = p.checkDev(ctx, base, log); err != nil {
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
			data, readErr := getResource(ctx, base, name, false)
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
	return errz.Err(parent.Err())
}

// Between deployments master may move. Validate the served snapshot against
// its own catalog, then report drift separately from broken links.
func (p *sitePlan) checkDev(ctx context.Context, base string, log io.Writer) error {
	cat, err := getResource(ctx, base, "dev/"+catalogFile, true)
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
		data, readErr := getResource(ctx, base, "dev/"+name, false)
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
		fmt.Fprintln(log, "development schemas differ from master since the last deployment")
	}
	return nil
}
