package cli

import (
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/internal/outputschema"
)

func configLocationContracts() []outputschema.Contract {
	return []outputschema.Contract{{
		Title: "sq config location --json", Description: "Location and origin of the configuration directory.",
		Root: outputschema.RootOf[jsonw.ConfigInfo]().WithExamples(exampleConfigLocation()),
	}}
}
