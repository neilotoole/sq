package main

import (
	"bytes"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	write("_redirects", "/version /version.json 200!\n")
	write("index.html", `<a href="https://sq.io/jsonschema/latest/missing.schema.json">missing</a>`)
	require.ErrorContains(t, p.build(dir), "broken schema link")
	write("index.html", `<a href="/jsonschema/latest/error.schema.json">error</a>`)
	require.NoError(t, p.build(dir))
	redirects, headers := read("_redirects"), read("_headers")
	require.Contains(t, redirects, "/version /version.json 200!")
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

func TestSiteResponses(t *testing.T) {
	h := siteHistory(t)
	p, err := h.publishedSite(h["v0.58.1"].inventory, "")
	require.NoError(t, err)
	require.NoError(t, p.withDevelopment(h["v0.58.0"].files))
	files, err := p.resources()
	require.NoError(t, err)
	for _, fault := range []string{"", "redirect", "stale", "wrong type", "cache", "missing", "cors", "drift"} {
		t.Run(fault, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				name := strings.TrimPrefix(r.URL.Path, publicSchema)
				w.Header().Set("Access-Control-Allow-Origin", "*")
				w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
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
			verifyErr := p.verify(t.Context(), srv.URL, fault == "drift", &log)
			switch fault {
			case "":
				require.NoError(t, verifyErr)
				require.NoError(t, p.preserve(t.Context(), srv.URL))
				older, planErr := history{first: h[first]}.publishedSite(h[first].inventory, first)
				require.NoError(t, planErr)
				require.ErrorContains(t, older.preserve(t.Context(), srv.URL), "drop or change")
			case "drift":
				require.NoError(t, verifyErr)
				require.Contains(t, log.String(), "differ from master")
				require.Error(t, p.verify(t.Context(), srv.URL, false, io.Discard))
			default:
				require.Error(t, verifyErr)
			}
		})
	}
	empty := httptest.NewServer(http.NotFoundHandler())
	defer empty.Close()
	require.Error(t, p.preserve(t.Context(), empty.URL))
	start, err := history{first: h[first]}.publishedSite(h[first].inventory, first)
	require.NoError(t, err)
	require.NoError(t, start.preserve(t.Context(), empty.URL))
	require.NoError(t, start.withDevelopment(h[first].files))
	require.NoError(t, start.preserve(t.Context(), empty.URL))
	distinct, err := history{first: h[first]}.publishedSite(h[first].inventory, first)
	require.NoError(t, err)
	dev, err := generate("dev", io.Discard)
	require.NoError(t, err)
	dev["error.schema.json"] = append(bytes.Clone(dev["error.schema.json"]), '\n')
	require.NoError(t, distinct.withDevelopment(dev))
	require.NoError(t, distinct.preserve(t.Context(), empty.URL))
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
	require.ErrorContains(t, start.preserve(t.Context(), partial.URL), "existing site")
	empty.Close()
	require.Error(t, start.preserve(t.Context(), empty.URL))
}
