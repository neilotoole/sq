package cli

import (
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/schemagen"
)

func configFileContract() schemagen.Contract {
	return schemagen.Contract{
		Title:       "sq jsonschema config",
		Description: "The sq.yml configuration file, including base options and data sources.",
		Generate:    configFileSchema,
		Examples:    configFileExamples(),
	}
}

func errorContract() schemagen.Contract {
	issue := schemagen.ModelOf[jsonw.ParseIssue]("ParseIssue", "A syntax error and its location in the input.").
		WithConstraints(schemagen.Minimum("line", 1), schemagen.Minimum("col", 1),
			schemagen.Minimum("start_char", 0), schemagen.Minimum("stop_char", 0))
	parse := schemagen.ModelOf[jsonw.ParseError]("ParseError", "An SLQ expression and its syntax errors.", issue).
		WithConstraints(schemagen.MinItems("issues", 1))
	stack := schemagen.ModelOf[jsonw.ErrorStack]("ErrorStack", "A stack trace recorded for an error.",
		schemagen.ModelOf[jsonw.StackError]("StackError", "The error associated with a trace."))
	return schemagen.Contract{
		Title:       "sq jsonschema error",
		Description: "A structured error written to stderr by sq when JSON error output is enabled.",
		Root: schemagen.RootOf[jsonw.ErrorDetail](parse, stack).
			WithExamples(jsonw.ErrorDetail{Error: "unknown source @missing"}, exampleParseError()),
	}
}

func themeContract() schemagen.Contract {
	return schemagen.Contract{
		Title:       "sq jsonschema theme",
		Description: "A YAML color theme for sq. Use the element names under styles to customize terminal output.",
		Generate:    theme.Schema,
		Examples:    themeExamples(),
	}
}
