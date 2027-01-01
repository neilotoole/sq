package cli

import (
	yaml "github.com/goccy/go-yaml"

	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/schemagen"
	"github.com/neilotoole/sq/libsq/core/errz"
)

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

// yamlExample keeps examples in the same syntax as the files users edit.
type yamlExample string

func (ex yamlExample) MarshalJSON() ([]byte, error) {
	b, err := yaml.YAMLToJSON([]byte(ex))
	return b, errz.Err(err)
}

func configFileExamples() schemagen.Examples {
	return schemagen.Examples{
		Values: []any{yamlExample(`config.version: v0.54.0
options:
  format: json
collection:
  active.source: "@sales"
  sources:
    - handle: "@sales"
      driver: postgres
      location: "postgres://reader:${env:SALES_PASSWORD}@db.example.com/sales"
      options:
        conn.max-open: 5`)},
		Definitions: map[string]schemagen.Examples{
			"Options": {Values: []any{yamlExample(`{format: json, header: true}`)}},
			"Source": {Values: []any{yamlExample(`handle: "@orders"
driver: csv
location: /data/orders.csv
options:
  driver.csv.empty-as-null: true`)}},
		},
	}
}

func themeExamples() schemagen.Examples {
	return schemagen.Examples{
		Values: []any{
			yamlExample(`title: Personal
extends: default
styles:
  header: { fg: yellow, attrs: [bold] }`),
			yamlExample(`title: Tide
dark:
  styles:
    header: { fg: "#76d6eb" }
light:
  styles:
    header: { fg: 24, attrs: [underline] }`),
		},
		Properties: schemagen.PropertyExamples{
			"title": {"Personal"}, "extends": {"default", "gruvbox"},
			"styles": {yamlExample(`header: { fg: cyan, attrs: [bold] }`)},
		},
		Definitions: map[string]schemagen.Examples{
			"color": {Values: []any{"cyan", 24, "#76d6eb"}},
			"style": {
				Values:     []any{yamlExample(`{ fg: cyan, bg: default, attrs: [bold] }`)},
				Properties: schemagen.PropertyExamples{"attrs": {[]string{"bold", "underline"}}},
			},
		},
	}
}
