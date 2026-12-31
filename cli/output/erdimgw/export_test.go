package erdimgw

import (
	"io"
	"io/fs"

	"github.com/neilotoole/sq/cli/output"
)

// LimitGarbage exports limitGarbage.
var LimitGarbage = limitGarbage

// NewSVGMetadataWriterFonts is like NewSVGMetadataWriter, but uses fonts as the
// machine's fonts.
func NewSVGMetadataWriterFonts(out, errOut io.Writer, fonts fs.FS) output.MetadataWriter {
	return &metadataWriter{out: out, errOut: errOut, draw: drawSVG, fonts: fonts}
}

// NewPNGMetadataWriterFonts is like NewPNGMetadataWriter, but uses fonts as the
// machine's fonts.
func NewPNGMetadataWriterFonts(out, errOut io.Writer, fonts fs.FS) output.MetadataWriter {
	return &metadataWriter{out: out, errOut: errOut, draw: drawPNG, fonts: fonts}
}
