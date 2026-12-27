package diff

import (
	"context"
	"testing"

	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/libsq/source/metadata"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/loccorpus"
)

// TestSourceMeta_Golden records the YAML that "sq diff" compares for a source,
// for each core location of the corpus, as a template and as resolved text.
func TestSourceMeta_Golden(t *testing.T) {
	reg := loccorpus.Setup(t)

	got := map[string]string{}
	for _, c := range loccorpus.Cases() {
		if !c.Core {
			continue
		}

		template, err := renderSourceMeta2YAML(&metadata.Source{Location: location.Parse(drivertype.None, c.Location)})
		if err != nil {
			template = golden.ErrText(err)
		}

		var resolved string
		src := &source.Source{Handle: "@" + c.Name, Type: c.Type, Location: location.Parse(c.Type, c.Location)}
		if src, err = driver.ResolveSourceSecrets(context.Background(), reg, src); err != nil {
			resolved = golden.ErrText(err)
		} else if resolved, err = renderSourceMeta2YAML(&metadata.Source{
			// The source is returned as it is if it has nothing to resolve.
			Location: location.ParseLiteral(src.Type, src.Location.Reveal()),
		}); err != nil {
			resolved = golden.ErrText(err)
		}

		got[c.Name] = "template:\n" + template + "resolved:\n" + resolved
	}
	golden.Check(t, "testdata/location_golden.txt", got)
}
