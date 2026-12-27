package location_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/loccorpus"
)

// TestLocation_Golden records what each function of the package that reads a
// location returns, for each location of the corpus.
func TestLocation_Golden(t *testing.T) {
	loccorpus.Setup(t)

	got := map[string]string{}
	for _, c := range loccorpus.Cases() {
		got[c.Name] = locationRecord(c)
	}
	golden.Check(t, "testdata/location_golden.txt", got)
}

func locationRecord(c loccorpus.Case) string {
	var sb strings.Builder
	add := func(name string, val any) {
		fmt.Fprintf(&sb, "%s: %q\n", name, fmt.Sprint(val))
	}

	loc := c.Location
	add("location", loc)
	add("Redact", location.Redact(loc))
	add("RedactLiteral", location.RedactLiteral(loc))
	add("RedactForDiagnostics", location.RedactForDiagnostics(loc, false))
	add("RedactForDiagnostics literal", location.RedactForDiagnostics(loc, true))
	add("ShortForDriver", location.ShortForDriver(loc, c.Type, false))
	add("ShortForDriver literal", location.ShortForDriver(loc, c.Type, true))
	add("StripSecrets", location.StripSecrets(loc))
	add("HasAmbiguousUserinfo", location.HasAmbiguousUserinfo(loc))
	add("Scheme", location.Scheme(loc))
	add("TypeOf", location.TypeOf(loc))

	// Only "error", because the next stage changes its text.
	name, err := location.Filename(loc)
	if err != nil {
		name = "error"
	}
	add("Filename", name)

	munged, err := location.MungeForDriver(c.Type, loc)
	if err != nil {
		munged = golden.ErrText(err)
	}
	add("MungeForDriver", munged)

	if refs, err := secret.ExtractRefs(loc); err != nil {
		add("ExtractRefs", golden.ErrText(err))
	} else {
		add("ExtractRefs", fmt.Sprintf("%+v", refs))
	}

	if fields, err := location.ParseFields(loc); err != nil {
		add("Parse", golden.ErrText(err))
	} else {
		add("Parse", fmt.Sprintf("%+v", *fields))
	}
	return sb.String()
}
