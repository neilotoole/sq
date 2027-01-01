package main

import (
	"bytes"
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/testh/tu"
)

func siteHistory(t *testing.T) history {
	t.Helper()
	h := history{}
	m := manifest{Revisions: map[string]record{}}
	for i, v := range []string{first, "v0.58.0"} {
		rev := []string{"rev1", "rev2"}[i]
		files, err := generate(rev, io.Discard)
		require.NoError(t, err)
		if i > 0 {
			files["error.schema.json"] = bytes.Replace(files["error.schema.json"],
				[]byte(`"title": "`), []byte(`"title": "New `), 1)
		}
		root, err := findRoot()
		require.NoError(t, err)
		snap, err := fromDisk(root, files)
		require.NoError(t, err)
		data, err := snap.archive()
		require.NoError(t, err)
		m.Revisions[rev] = record{v, describe(v, data)}
		h[v] = tagged{manifest{maps.Clone(m.Revisions)}, rev, snap, true}
	}
	h["v0.58.1"] = h["v0.58.0"]
	require.NoError(t, h.verify())
	return h
}

func TestSiteHistory(t *testing.T) {
	h := siteHistory(t)
	m := h["v0.58.1"].inventory
	_, err := h.publishedSite(m, "v0.58.0")
	require.ErrorContains(t, err, "latest stable")
	_, err = h.publishedSite(h[first].inventory, "")
	require.ErrorContains(t, err, "rev2")
	p, err := h.publishedSite(m, "v0.58.1")
	require.NoError(t, err)
	require.Equal(t, map[string]string{first: "rev1", "v0.58.0": "rev2", "v0.58.1": "rev2", "latest": "rev2"}, p.aliases)
	require.NoError(t, p.withDevelopment(nil))
	require.NotContains(t, p.aliases, "dev")
	require.NoError(t, p.withDevelopment(h[first].files))
	require.Equal(t, "rev1", p.aliases["dev"])
	broken := maps.Clone(h[first].files)
	delete(broken, catalogFile)
	require.ErrorContains(t, p.withDevelopment(broken), "changed frozen")
	delete(h, "v0.58.1")
	candidate := h["v0.58.0"]
	candidate.published = false
	h["v0.58.0"] = candidate
	p, err = h.publishedSite(m, first)
	require.NoError(t, err)
	require.Len(t, p.Revisions, 1)
	require.NotContains(t, p.trees, "rev2")
	require.ErrorContains(t, p.withDevelopment(candidate.files), "unpublished")
	dev, err := generate("dev", io.Discard)
	require.NoError(t, err)
	require.NoError(t, p.withDevelopment(dev))
	require.Equal(t, "rev1", p.aliases["dev"])
	p, err = h.publishedSite(m, first)
	require.NoError(t, err)
	dev["error.schema.json"] = append(bytes.Clone(dev["error.schema.json"]), '\n')
	require.NoError(t, p.withDevelopment(dev))
	require.NotContains(t, p.aliases, "dev")
	require.Equal(t, dev, p.trees["dev"])
	dev["error.schema.json"] = h[first].files["error.schema.json"]
	require.ErrorContains(t, p.withDevelopment(dev), "wrong identifier")
	delete(dev, "error.schema.json")
	require.ErrorContains(t, p.withDevelopment(dev), "inconsistent")
}

func TestSiteBuild(t *testing.T) {
	h := siteHistory(t)
	p, err := h.publishedSite(h["v0.58.1"].inventory, "")
	require.NoError(t, err)
	dir := tu.TempDir(t)
	write := func(name, value string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600))
	}
	read := func(name string) string {
		data, readErr := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, readErr)
		return string(data)
	}
	write("_headers", "/*\n  Access-Control-Allow-Origin: *\n")
	root, err := findRoot()
	require.NoError(t, err)
	static, err := os.ReadFile(filepath.Join(root, "site", "static", "_redirects"))
	require.NoError(t, err)
	write("_redirects", string(static))
	write("index.html", `<a href="https://sq.io/jsonschema/latest/missing.schema.json">missing</a>`)
	require.ErrorContains(t, p.build(dir), "broken schema link")
	write("index.html", `<a href="/jsonschema/latest/error.schema.json">error</a>`)
	require.NoError(t, p.build(dir))
	redirects, headers := read("_redirects"), read("_headers")
	require.Contains(t, redirects, "/version /version.json 200!")
	require.Contains(t, redirects, "\n/jsonschema/ /docs/jsonschema/ 302\n")
	require.Contains(t, redirects, "/jsonschema/latest/*  /jsonschema/rev2/:splat  200")
	require.Contains(t, headers, "/jsonschema/v0.57.0/error.schema.json\n  Content-Type: application/schema+json")
	require.Contains(t, headers, "/jsonschema/latest/cmd/*")
	require.Equal(t, string(h[first].files[catalogFile]), read("jsonschema/rev1/"+catalogFile))
	require.NoFileExists(t, filepath.Join(dir, "jsonschema/rev1/REVISION"))
	require.NoError(t, p.build(dir))
	require.Equal(t, redirects, read("_redirects"))
	require.Equal(t, headers, read("_headers"))
	write("jsonschema/README.md", "keep")
	require.ErrorContains(t, p.build(dir), "unexpected website resource")
	require.Equal(t, "keep", read("jsonschema/README.md"))
}

type siteTransport func(*http.Request) (*http.Response, error)

func (f siteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// Use a fake transport so synctest can advance both backoffs without real I/O.
func TestSiteRetries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		statuses []int
		wantErr  string
	}{
		{"gateway", []int{502, 503, 200}, ""},
		{"timeout", []int{504, 200}, ""},
		{"exhausted", []int{500, 500, 502}, "502 Bad Gateway"},
		{"connection closed", []int{0, 200}, ""},
		{"missing", []int{404}, "404 Not Found"},
		{"redirect", []int{301}, "301 Moved Permanently"},
		{"invalid headers", []int{200}, "CORS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var log bytes.Buffer
				site := newSiteReader("https://example.org", &log)
				calls := 0
				site.client.Transport = siteTransport(func(req *http.Request) (*http.Response, error) {
					require.Equal(t, publicSchema+catalogFile, req.URL.Path)
					require.Less(t, calls, len(tc.statuses))
					status := tc.statuses[calls]
					calls++
					if status == 0 {
						return nil, io.ErrUnexpectedEOF
					}
					w := httptest.NewRecorder()
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
					if tc.name != "invalid headers" {
						w.Header().Set("Access-Control-Allow-Origin", "*")
					}
					w.WriteHeader(status)
					_, _ = w.WriteString("{}")
					return w.Result(), nil
				})
				start := time.Now()
				got, err := site.get(t.Context(), catalogFile, false)
				require.Equal(t, len(tc.statuses), calls)
				require.Equal(t, []time.Duration{0, time.Second, 4 * time.Second}[calls-1], time.Since(start))
				require.Equal(t, calls-1, strings.Count(log.String(), "retrying"))
				if tc.wantErr != "" {
					require.ErrorContains(t, err, tc.wantErr)
					return
				}
				require.NoError(t, err)
				require.Equal(t, "{}", string(got))
			})
		})
	}
}

func TestSiteRetryCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		site := newSiteReader("https://example.org", io.Discard)
		calls := 0
		site.client.Transport = siteTransport(func(*http.Request) (*http.Response, error) {
			calls++
			return nil, io.ErrUnexpectedEOF
		})
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := site.get(ctx, catalogFile, false)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, 1, calls)
		require.Equal(t, 50*time.Millisecond, time.Since(start))
	})
}

func TestSiteRootRedirect(t *testing.T) {
	const policy = "public, max-age=0, must-revalidate"
	for _, tc := range []struct {
		name     string
		status   int
		location string
		cache    string
		wantErr  string
	}{
		{"relative", 302, "/docs/jsonschema/", policy, ""},
		{"absolute", 302, "https://example.org/docs/jsonschema/", policy, ""},
		{"permanent", 301, "/docs/jsonschema/", policy, "expected 302"},
		{"missing location", 302, "", policy, "expected 302"},
		{"wrong path", 302, "/docs/", policy, "expected 302"},
		{"wrong origin", 302, "https://other.example.org/docs/jsonschema/", policy, "expected 302"},
		{"no redirect", 200, "/docs/jsonschema/", policy, "expected 302"},
		{"missing cache policy", 302, "/docs/jsonschema/", "", "Cache-Control"},
		{"long cache lifetime", 302, "/docs/jsonschema/", "public, max-age=31536000", "Cache-Control"},
		{"missing revalidation", 302, "/docs/jsonschema/", "public, max-age=0", "missing revalidation policy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			site := newSiteReader("https://example.org", io.Discard)
			site.client.Transport = siteTransport(func(req *http.Request) (*http.Response, error) {
				require.Equal(t, publicSchema, req.URL.Path)
				w := httptest.NewRecorder()
				if tc.location != "" {
					w.Header().Set("Location", tc.location)
				}
				if tc.cache != "" {
					w.Header().Set("Cache-Control", tc.cache)
				}
				w.WriteHeader(tc.status)
				resp := w.Result()
				resp.Request = req // Resolve relative Location headers as the HTTP transport does.
				return resp, nil
			})
			_, err := site.getPath(t.Context(), publicSchema, false)
			if tc.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantErr)
			}
		})
	}
}

func TestSiteResponses(t *testing.T) {
	h := siteHistory(t)
	p, err := h.publishedSite(h["v0.58.1"].inventory, "")
	require.NoError(t, err)
	require.NoError(t, p.withDevelopment(h["v0.58.0"].files))
	files, err := p.resources()
	require.NoError(t, err)
	for _, tc := range []struct {
		fault   string
		root    string
		wantErr string
	}{
		{},
		{fault: "redirect"},
		{fault: "stale"},
		{fault: "wrong type"},
		{fault: "cache"},
		{fault: "missing"},
		{fault: "cors"},
		{fault: "drift"},
		{"missing root", "/jsonschema", "expected 302"},
		{"missing root", "/jsonschema/", "expected 302"},
		{"wrong target", "/jsonschema", "expected 302"},
		{"wrong target", "/jsonschema/", "expected 302"},
		{"missing cache policy", "/jsonschema", "missing Cache-Control"},
		{"missing cache policy", "/jsonschema/", "missing Cache-Control"},
	} {
		t.Run(tc.fault+tc.root, func(t *testing.T) {
			fault := tc.fault
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
				if r.URL.Path == "/jsonschema" || r.URL.Path == "/jsonschema/" {
					target := "/docs/jsonschema/"
					if r.URL.Path == tc.root {
						switch fault {
						case "missing root":
							http.NotFound(w, r)
							return
						case "wrong target":
							target = "/docs/"
						case "missing cache policy":
							w.Header().Del("Cache-Control")
						}
					}
					http.Redirect(w, r, target, http.StatusFound)
					return
				}
				name := strings.TrimPrefix(r.URL.Path, publicSchema)
				w.Header().Set("Access-Control-Allow-Origin", "*")
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				if strings.HasSuffix(name, ".schema.json") {
					w.Header().Set("Content-Type", "application/schema+json")
				}
				data := files[p.resolve(name)]
				if fault == "drift" && strings.HasPrefix(name, "dev/") {
					data = files["rev1/"+strings.TrimPrefix(name, "dev/")]
				}
				if name == "latest/error.schema.json" {
					switch fault {
					case "redirect":
						w.WriteHeader(http.StatusFound)
						return
					case "stale":
						data = []byte("{}")
					case "wrong type":
						w.Header().Set("Content-Type", "application/json")
					case "cache":
						w.Header().Add("Cache-Control", "max-age=31536000")
					case "missing":
						http.NotFound(w, r)
						return
					case "cors":
						w.Header().Del("Access-Control-Allow-Origin")
					}
				}
				_, _ = w.Write(data)
			}))
			defer srv.Close()
			var log bytes.Buffer
			site := newSiteReader(srv.URL, &log)
			verifyErr := p.verify(t.Context(), site, fault == "drift")
			if tc.root != "" {
				want := tc.root + ": " + tc.wantErr
				require.ErrorContains(t, verifyErr, want)
				require.ErrorContains(t, p.verify(t.Context(), site, true), want)
				return
			}
			switch fault {
			case "":
				require.NoError(t, verifyErr)
				require.NoError(t, p.verify(t.Context(), site, true))
				require.NoError(t, p.preserve(t.Context(), site))
				older, planErr := history{first: h[first]}.publishedSite(h[first].inventory, first)
				require.NoError(t, planErr)
				require.ErrorContains(t, older.preserve(t.Context(), site), "drop or change")
			case "redirect":
				require.ErrorContains(t, verifyErr, "latest/error.schema.json: 302")
				require.ErrorContains(t, p.verify(t.Context(), site, true), "latest/error.schema.json: 302")
			case "drift":
				require.NoError(t, verifyErr)
				require.Contains(t, log.String(), "differ from master")
				require.Error(t, p.verify(t.Context(), site, false))
			default:
				require.Error(t, verifyErr)
			}
		})
	}
	empty := httptest.NewServer(http.NotFoundHandler())
	defer empty.Close()
	require.Error(t, p.preserve(t.Context(), newSiteReader(empty.URL, io.Discard)))
	start, err := history{first: h[first]}.publishedSite(h[first].inventory, first)
	require.NoError(t, err)
	require.NoError(t, start.preserve(t.Context(), newSiteReader(empty.URL, io.Discard)))
	require.NoError(t, start.withDevelopment(h[first].files))
	require.NoError(t, start.preserve(t.Context(), newSiteReader(empty.URL, io.Discard)))
	distinct, err := history{first: h[first]}.publishedSite(h[first].inventory, first)
	require.NoError(t, err)
	dev, err := generate("dev", io.Discard)
	require.NoError(t, err)
	dev["error.schema.json"] = append(bytes.Clone(dev["error.schema.json"]), '\n')
	require.NoError(t, distinct.withDevelopment(dev))
	require.NoError(t, distinct.preserve(t.Context(), newSiteReader(empty.URL, io.Discard)))
	partial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, manifestFile) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Cache-Control", "public,max-age=0,must-revalidate")
		_, _ = w.Write(h[first].files[catalogFile])
	}))
	defer partial.Close()
	require.ErrorContains(t, start.preserve(t.Context(), newSiteReader(partial.URL, io.Discard)), "existing site")
	empty.Close()
	require.Error(t, start.preserve(t.Context(), newSiteReader(empty.URL, io.Discard)))
}
