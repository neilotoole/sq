package files

import (
	"path/filepath"
	"testing"

	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/loccorpus"
	"github.com/neilotoole/sq/testh/tu"
)

// TestCacheKey_Golden records the cache key of a source, and the name of its
// download dir, for each location of the corpus. If either changes, sq stops
// finding what it has cached.
func TestCacheKey_Golden(t *testing.T) {
	loccorpus.Setup(t)
	fs := &Files{cacheDir: tu.TempDir(t)}

	got := map[string]string{}
	for _, c := range loccorpus.Cases() {
		// Catalog and Schema are set so that a change in the order of the
		// fields changes the hash.
		src := &source.Source{
			Handle:   "@" + c.Name,
			Type:     c.Type,
			Location: location.Parse(c.Type, c.Location),
			Catalog:  "cat",
			Schema:   "sch",
		}

		dlDir, _, err := fs.downloadPaths(src)
		if err != nil {
			got[c.Name] = golden.ErrText(err)
			continue
		}
		got[c.Name] = "sourceHash: " + fs.sourceHash(src) + "\ndownload dir: " + filepath.Base(dlDir)
	}
	golden.Check(t, "testdata/location_golden.txt", got)
}
