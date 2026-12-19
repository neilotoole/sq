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

func addContracts() []outputschema.Contract {
	return []outputschema.Contract{{
		Title: "sq add ./sakila.db --json", Description: "The newly configured source.",
		Root: configuredSourceModel().WithExamples(exampleAddedSource()),
	}}
}

func moveContracts() []outputschema.Contract {
	return []outputschema.Contract{
		{
			Mode: moveSource, Title: "sq mv @pg @sakila/pg --json",
			Description: "The source with its new handle after a rename or move.",
			Root:        configuredSourceModel().WithExamples(exampleConfiguredSource()),
		},
		{
			Mode: moveGroup, Title: "sq mv staging sakila --json",
			Description: "The renamed group with its sources and subgroups.",
			Root:        groupModel().WithExamples(exampleMovedGroup()),
		},
	}
}

func removeContracts() []outputschema.Contract {
	return []outputschema.Contract{{
		Title:       "sq rm @sakila/pg --json",
		Description: "The removed sources, including sources in removed groups. An empty result is an empty array.",
		Root: outputschema.RootOf[[]*source.Source](configuredSourceModel()).
			WithExamples([]*source.Source{exampleConfiguredSource()}, []*source.Source{}),
	}}
}

func srcContracts() []outputschema.Contract {
	return []outputschema.Contract{{
		Title: "sq src --json", Description: "The active data source, or null when none is active.", Nullable: true,
		Root: configuredSourceModel().WithExamples(exampleConfiguredSource(), nil),
	}}
}

func groupModel() outputschema.Model {
	return outputschema.RecursiveRoot[source.Group]("Group", "A group with its direct sources and child groups.",
		configuredSourceModel())
}

func groupContracts() []outputschema.Contract {
	return []outputschema.Contract{{
		Title: "sq group --json", Description: "The active group, its sources and its subgroups.",
		Root: groupModel().WithExamples(exampleSourceGroup()),
	}}
}

func listContracts() []outputschema.Contract {
	coll := exampleCollection()
	return []outputschema.Contract{
		{
			Title: "sq ls --json",
			Description: "Sources in the selected group and its descendants. " +
				"With no group argument, sq uses the active group.",
			Root: outputschema.RootFor(reflect.TypeOf(coll.Data()), configuredSourceModel()).WithExamples(coll.Data()),
		},
		{
			Mode: flag.ListGroup, Title: "sq ls --group --json",
			Description: "The selected group, its sources and its subgroups. " +
				"With no group argument, sq starts at the root.",
			Root: groupModel().WithExamples(exampleSourceGroup()),
		},
	}
}
