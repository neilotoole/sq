package diffdoc_test

import (
	"bytes"
	"context"
	"io"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/diffdoc"
)

// TestColorizer_singleCharLines exercises the single-character (length == 1)
// diff lines: a bare marker with no content. Each marker must be colorized with
// the same color the multi-character path would use. This guards against the
// former bug where the single-char branch was unreachable (gated on the
// impossible length == 0) and miscolored "+" as a deletion.
func TestColorizer_singleCharLines(t *testing.T) {
	seqs := func(c *colorz.Style) (prefix, suffix string) {
		s := colorz.ExtractSeqs(c)
		return string(s.Prefix), string(s.Suffix)
	}

	clrs := diffdoc.NewColors()
	delP, delS := seqs(clrs.Deletion)
	insP, insS := seqs(clrs.Insertion)
	ctxP, ctxS := seqs(clrs.Context)
	cmdP, cmdS := seqs(clrs.CmdTitle)

	// Guard the guard: if any sequence were empty, or deletion and insertion
	// shared a color, the table assertions could pass without actually
	// validating colorization. Fail loudly instead.
	require.NotEmpty(t, delP)
	require.NotEmpty(t, insP)
	require.NotEqual(t, delP, insP, "deletion and insertion must use distinct colors")

	testCases := []struct {
		name string
		in   string
		want string
	}{
		{name: "deletion", in: "-", want: delP + "-" + delS + "\n"},
		{name: "insertion", in: "+", want: insP + "+" + insS + "\n"},
		{name: "context", in: " ", want: ctxP + " " + ctxS + "\n"},
		{name: "command", in: "x", want: cmdP + "x" + cmdS + "\n"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			r := diffdoc.NewColorizer(context.Background(), diffdoc.NewColors(), bytes.NewReader([]byte(tc.in)))
			got, err := io.ReadAll(r)
			require.NoError(t, err)
			require.Equal(t, tc.want, string(got))
		})
	}
}

func TestNewColorizer(t *testing.T) {
	f, err := os.Open("testdata/kubla.monochrome.patch")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, f.Close()) })
	fi, err := f.Stat()
	require.NoError(t, err)

	clrs := diffdoc.NewColors()
	r := diffdoc.NewColorizer(context.Background(), clrs, f)

	got := &bytes.Buffer{}
	require.NoError(t, err)

	n, err := io.Copy(got, r)
	require.NoError(t, err)
	require.GreaterOrEqual(t, n, fi.Size())

	colorFixture, err := os.ReadFile("testdata/kubla.color.patch")
	require.NoError(t, err)
	require.Equal(t, colorFixture, got.Bytes())
}

// TestColorizeHunks_sectionComment verifies that the text after the second "@@"
// of a hunk header has the section comment's color, and that a header without
// such text is one section.
func TestColorizeHunks_sectionComment(t *testing.T) {
	clrs := diffdoc.NewColors()
	require.NotEqual(t, clrs.Section.Sprint("x"), clrs.SectionComment.Sprint("x"))

	testCases := []struct {
		in, want string
	}{
		{"@@ -2,3 +2,3 @@", clrs.Section.Sprint("@@ -2,3 +2,3 @@")},
		{"@@ -2,3 +2,3 @@ rows 2-4", clrs.Section.Sprint("@@ -2,3 +2,3 @@") + clrs.SectionComment.Sprint(" rows 2-4")},
		{"@@", clrs.Section.Sprint("@@")},
	}

	for _, tc := range testCases {
		t.Run(tc.in, func(t *testing.T) {
			got := &bytes.Buffer{}
			require.NoError(t, diffdoc.ColorizeHunks(context.Background(), got, clrs, tc.in+"\n"))
			require.Equal(t, tc.want+"\n", got.String())

			mono := clrs.Clone()
			mono.EnableColor(false)
			got.Reset()
			require.NoError(t, diffdoc.ColorizeHunks(context.Background(), got, mono, tc.in+"\n"))
			require.Equal(t, tc.in+"\n", got.String())
		})
	}
}

// TestColors_Clone verifies that Colors.Clone handles a nil receiver, handles
// nil style fields, produces independent style instances, and keeps
// EnableColor independent.
func TestColors_Clone(t *testing.T) {
	t.Parallel()

	var nilColors *diffdoc.Colors
	require.Nil(t, nilColors.Clone())

	sparse := &diffdoc.Colors{ShowHeader: true}
	sparseClone := sparse.Clone()
	require.NotNil(t, sparseClone)
	require.True(t, sparseClone.ShowHeader)
	require.Nil(t, sparseClone.Header)

	c := diffdoc.NewColors()
	origHeaderOut := c.Header.Sprint("hdr")

	cl := c.Clone()
	require.NotSame(t, c, cl)

	origFields := []*colorz.Style{
		c.CmdTitle, c.Header, c.Section, c.SectionComment,
		c.Insertion, c.Deletion, c.Context,
	}
	clonedFields := []*colorz.Style{
		cl.CmdTitle, cl.Header, cl.Section, cl.SectionComment,
		cl.Insertion, cl.Deletion, cl.Context,
	}
	for i := range origFields {
		require.NotSame(t, origFields[i], clonedFields[i])
		require.True(t, origFields[i].Equal(clonedFields[i]))
	}

	// Disabling color on a clone must not affect c.
	cl.EnableColor(false)
	require.True(t, cl.IsMonochrome())
	require.False(t, c.IsMonochrome())
	require.Equal(t, origHeaderOut, c.Header.Sprint("hdr"))
	require.Equal(t, "hdr", cl.Header.Sprint("hdr"))
}
