package cli

import (
	"github.com/neilotoole/sq/cli/schemagen"
	"github.com/neilotoole/sq/libsq/driver"
)

func driverListContracts() []schemagen.Contract {
	drv := schemagen.ModelOf[driver.Metadata]("Driver", "A database or document driver available to sq.").
		WithExamples(exampleCSVDriver()).
		WithPropertyExamples(exampleDriverProperties())
	driverList := schemagen.RootOf[[]driver.Metadata](drv).WithExamples(metadataExample(exampleDriverList))
	return []schemagen.Contract{{
		Title:       "sq driver ls --json",
		Description: "Drivers available to sq.",
		Root:        driverList,
	}}
}
