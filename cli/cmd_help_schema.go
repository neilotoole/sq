package cli

import "github.com/neilotoole/sq/cli/schemagen"

func helpContracts() []schemagen.Contract {
	command := schemagen.ModelOf[helpCommand]("Command", "One command and its immediate relationships.",
		schemagen.ModelOf[helpArgument]("Argument", "A positional argument.",
			schemagen.ModelOf[argumentForm]("ArgumentForm", "One way to specify an argument.")),
		schemagen.ModelOf[helpMode]("Mode", "A command output mode and its JSON Schema."),
		schemagen.ModelOf[helpFlag]("Flag", "A local or inherited flag."))
	return []schemagen.Contract{{
		Title: "sq help --json", Description: "The public command inventory or the selected command and its descendants.",
		Root: schemagen.RootOf[helpInventory](schemaInfoModel(), command).WithExamples(exampleHelp()),
	}}
}
