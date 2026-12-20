package cli

import "github.com/neilotoole/sq/cli/output/jsonw"

func exampleParseError() jsonw.ErrorDetail {
	return jsonw.ErrorDetail{
		Error: "syntax error at line 1, col 10: unexpected ')'",
		ParseError: &jsonw.ParseError{
			Input: ".actor | )",
			Issues: []jsonw.ParseIssue{{
				Line: 1, Col: 10, StartChar: new(9), StopChar: new(9),
				Token: ")", Msg: "unexpected ')'",
			}},
		},
	}
}
