package location_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/golden"
	"github.com/neilotoole/sq/testh/loccorpus"
)

// TestLocation_Golden records what each function of the package that reads a
// location returns, for each location of the corpus. An entry that's named
// after a function which is now a method of Loc keeps its name.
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
	tmpl, literal := location.Parse(c.Type, loc), location.ParseLiteral(c.Type, loc)
	add("location", loc)
	add("Redact", tmpl.Display())
	add("RedactLiteral", literal.Display())
	add("RedactForDiagnostics", tmpl.String())
	add("RedactForDiagnostics literal", literal.String())
	add("ShortForDriver", tmpl.Short())
	add("ShortForDriver literal", literal.Short())
	add("StripSecrets", tmpl.Stripped())
	add("HasAmbiguousUserinfo", tmpl.Ambiguous())
	add("Scheme", tmpl.Scheme())
	add("TypeOf", tmpl.Kind())

	// Only "error": TestLoc_Filename_ErrorOmitsSecret checks its text.
	name, err := tmpl.Filename()
	if err != nil {
		name = "error"
	}
	add("Filename", name)

	munged, err := location.MungeForDriver(c.Type, loc)
	if err != nil {
		munged = golden.ErrText(err)
	}
	add("MungeForDriver", munged)

	if refs, err := tmpl.Refs(); err != nil {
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
