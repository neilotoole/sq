package erdimgw

import (
	"bytes"
	"fmt"
	"html"
	"regexp"
	"strconv"

	"github.com/xo/zuzu/text"
)

var (
	svgTextRegex     = regexp.MustCompile(`<text ([^>]*)>([^<]+)</text>`)
	svgFontSizeRegex = regexp.MustCompile(`\bfont-size="([0-9.]+)"`)
	svgBold          = []byte(`font-weight="bold"`)
)

// fitSVGText adds a textLength attribute to each text element in svg, an
// image written by zuzu.
//
// zuzu sizes each table cell to fit its text in IBM Plex Sans, but the SVG only
// names that font, and few machines have it. In another font, the text may be
// wider than its cell. With textLength, the viewer adjusts the text to the
// width that it has in IBM Plex Sans. The alternative is to embed the font,
// which would add 1.6MB to each SVG.
//
// A text with characters that IBM Plex Sans lacks is left as it is.
func fitSVGText(svg []byte) []byte {
	est := text.NewEstimate()
	return svgTextRegex.ReplaceAllFunc(svg, func(elem []byte) []byte {
		m := svgTextRegex.FindSubmatch(elem)
		attrs, content := m[1], html.UnescapeString(string(m[2]))
		sizeMatch := svgFontSizeRegex.FindSubmatch(attrs)
		if sizeMatch == nil || len(est.Missing(content)) > 0 {
			return elem
		}
		size, err := strconv.ParseFloat(string(sizeMatch[1]), 64)
		if err != nil {
			return elem
		}

		font := text.Font{Family: text.Family, Size: size, Weight: 400}
		if bytes.Contains(attrs, svgBold) {
			font.Weight = 700
		}
		width := est.Width(font, content)
		if width <= 0 {
			return elem
		}
		return fmt.Appendf(nil, `<text %s textLength="%.2f" lengthAdjust="spacingAndGlyphs">%s</text>`,
			attrs, width, m[2])
	})
}
