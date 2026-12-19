package cli

import (
	"reflect"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/internal/outputschema"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
)

// Only source-scoped options belong here. Drivers may add other properties.
func sourceOptionsModel() outputschema.Model {
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)
	props := make(map[string]outputschema.Property)
	for _, opt := range reg.Opts() {
		if !opt.HasTag(options.TagSource) {
			continue
		}
		var typ string
		switch opt.(type) {
		case options.Bool:
			typ = "boolean"
		case options.Int:
			typ = "integer"
		case options.Duration, options.String:
			typ = "string"
		default:
			// Leave new option kinds open until their JSON representation is known.
			continue
		}
		props[opt.Key()] = outputschema.Property{Type: typ, Description: opt.Usage()}
	}
	return outputschema.ModelOf[options.Options]("SourceOptions",
		"Settings specific to this source. Durations use strings such as 30s.").
		WithProperties(props).WithConstraints(outputschema.MinProperties(1))
}

func configuredSourceModel() outputschema.Model {
	return outputschema.ModelOf[source.Source]("Source", "A configured data source.", sourceOptionsModel())
}

func srcContracts() []outputschema.Contract {
	return []outputschema.Contract{{
		Title: "sq src --json", Description: "The active data source, or null when none is active.", Nullable: true,
		Root: configuredSourceModel().WithExamples(exampleConfiguredSource(), nil),
	}}
}

func groupModel() outputschema.Model {
	return outputschema.RecursiveRoot[source.Group]("Group", "A group with its direct sources and child groups.",
		configuredSourceModel()).WithExamples(exampleSourceGroup())
}

func groupContracts() []outputschema.Contract {
	return []outputschema.Contract{{
		Title: "sq group --json", Description: "The active group, its sources and its subgroups.", Root: groupModel(),
	}}
}

func listContracts() []outputschema.Contract {
	coll := exampleCollection()
	return []outputschema.Contract{
		{
			Title: "sq ls --json", Description: "Configured sources in the selected group and its descendants.",
			Root: outputschema.RootFor(reflect.TypeOf(coll.Data()), configuredSourceModel()).WithExamples(coll.Data()),
		},
		{
			Mode: flag.ListGroup, Title: "sq ls --group --json",
			Description: "Groups and their sources under the selected group.", Root: groupModel(),
		},
	}
}
