package cli

import (
	"github.com/neilotoole/sq/internal/outputschema"
	"github.com/neilotoole/sq/libsq/driver"
)

func driverListContract() outputschema.Contract {
	drv := outputschema.ModelOf[driver.Metadata]("Driver", "A database or document driver available to sq.").
		WithExamples(exampleCSVDriver()).
		WithPropertyExamples(exampleDriverProperties())
	driverList := outputschema.RootOf[[]driver.Metadata](drv).WithMetadataExample(exampleDriverList)
	return outputschema.Contract{
		Command:     "driver ls",
		Title:       "sq driver ls --json",
		Description: "Drivers available to sq.",
		Root:        driverList,
	}
}
