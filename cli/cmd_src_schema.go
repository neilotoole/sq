package cli

import (
	"reflect"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/schemagen"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
)

// Only source-scoped options belong here. Drivers may add other properties.
func sourceOptionsModel() schemagen.Model {
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)
	props := make(map[string]schemagen.Property)
	for _, opt := range reg.VisibleOpts(nil) {
		if !opt.HasTag(options.TagSource) {
			continue
		}
		props[opt.Key()] = optionSchemaProperty(opt)
	}
	return schemagen.ModelOf[options.Options]("SourceOptions",
		"Settings specific to this source. Durations use strings such as 30s.").
		WithProperties(props).WithConstraints(schemagen.MinProperties(1))
}

func configuredSourceModel() schemagen.Model {
	return schemagen.ModelOf[source.Record]("Source", "A configured data source.", sourceOptionsModel())
}

func addContracts() []schemagen.Contract {
	return []schemagen.Contract{{
		Title: "sq add ./sakila.db --json", Description: "The newly configured source.",
		Root: configuredSourceModel().WithExamples(exampleRecord(exampleAddedSource())),
	}}
}

func moveContracts() []schemagen.Contract {
	return []schemagen.Contract{
		{
			Mode: moveSource, Title: "sq mv @pg @sakila/pg --json",
			Description: "The source with its new handle after a rename or move.",
			Root:        configuredSourceModel().WithExamples(exampleRecord(exampleConfiguredSource())),
		},
		{
			Mode: moveGroup, Title: "sq mv staging sakila --json",
			Description: "The renamed group with its sources and subgroups.",
			Root:        groupModel().WithExamples(exampleGroupRecord(exampleMovedGroup())),
		},
	}
}

func removeContracts() []schemagen.Contract {
	return []schemagen.Contract{{
		Title:       "sq rm @sakila/pg --json",
		Description: "The removed sources, including sources in removed groups. An empty result is an empty array.",
		Root: schemagen.RootOf[[]*source.Record](configuredSourceModel()).
			WithExamples([]*source.Record{exampleRecord(exampleConfiguredSource())}, []*source.Record{}),
	}}
}

func srcContracts() []schemagen.Contract {
	return []schemagen.Contract{{
		Title: "sq src --json", Description: "The active data source, or null when none is active.", Nullable: true,
		Root: configuredSourceModel().WithExamples(exampleRecord(exampleConfiguredSource()), nil),
	}}
}

func groupModel() schemagen.Model {
	return schemagen.RecursiveRoot[source.GroupRecord]("Group", "A group with its direct sources and child groups.",
		configuredSourceModel())
}

func groupContracts() []schemagen.Contract {
	return []schemagen.Contract{{
		Title: "sq group --json", Description: "The active group, its sources and its subgroups.",
		Root: groupModel().WithExamples(exampleGroupRecord(exampleSourceGroup())),
	}}
}

func listContracts() []schemagen.Contract {
	coll := exampleCollection().Record(location.Loc.Display)
	return []schemagen.Contract{
		{
			Title: "sq ls --json",
			Description: "Sources in the selected group and its descendants. " +
				"With no group argument, sq uses the active group.",
			Root: schemagen.RootFor(reflect.TypeOf(coll), configuredSourceModel()).WithExamples(coll),
		},
		{
			Mode: flag.ListGroup, Title: "sq ls --group --json",
			Description: "The selected group, its sources and its subgroups. " +
				"With no group argument, sq starts at the root.",
			Root: groupModel().WithExamples(exampleGroupRecord(exampleSourceGroup())),
		},
	}
}
