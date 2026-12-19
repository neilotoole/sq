package cli

import "github.com/neilotoole/sq/internal/outputschema"

func helpContracts() []outputschema.Contract {
	command := outputschema.ModelOf[helpCommand]("Command", "One command and its immediate relationships.",
		outputschema.ModelOf[helpArgument]("Argument", "A positional argument.",
			outputschema.ModelOf[argumentForm]("ArgumentForm", "One way to specify an argument.")),
		outputschema.ModelOf[helpMode]("Mode", "An output mode with a published JSON Schema."),
		outputschema.ModelOf[helpFlag]("Flag", "A local or inherited flag."))
	return []outputschema.Contract{{
		Title: "sq help --json", Description: "The public command inventory or the selected command and its descendants.",
		Root: outputschema.RootOf[helpInventory](schemaInfoModel(), command).WithExamples(exampleHelp()),
	}}
}
