package cli

import (
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/internal/outputschema"
)

func errorContract() outputschema.Contract {
	issue := outputschema.ModelOf[jsonw.ParseIssue]("ParseIssue", "A syntax error and its location in the input.").
		WithConstraints(outputschema.Minimum("line", 1), outputschema.Minimum("col", 1),
			outputschema.Minimum("start_char", 0), outputschema.Minimum("stop_char", 0))
	parse := outputschema.ModelOf[jsonw.ParseError]("ParseError", "An SLQ expression and its syntax errors.", issue).
		WithConstraints(outputschema.MinItems("issues", 1))
	stack := outputschema.ModelOf[jsonw.ErrorStack]("ErrorStack", "A stack trace recorded for an error.",
		outputschema.ModelOf[jsonw.StackError]("StackError", "The error associated with a trace."))
	return outputschema.Contract{
		Title:       "sq jsonschema error",
		Description: "A structured error written to stderr by sq when JSON error output is enabled.",
		Root: outputschema.RootOf[jsonw.ErrorDetail](parse, stack).
			WithExamples(jsonw.ErrorDetail{Error: "unknown source @missing"}, exampleParseError()),
	}
}
