package cli

import (
	"bytes"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/jsonw"
)

// metadataExample renders a complete response with the command's JSON writer.
// Only the selected contract invokes the callback, using fixed input data.
type metadataExample func(output.MetadataWriter) error

func (e metadataExample) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	pr := output.NewPrinting()
	pr.EnableColor(false)
	pr.Compact = true
	if err := e(jsonw.NewMetadataWriter(&buf, pr)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
