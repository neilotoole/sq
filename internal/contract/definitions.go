// Package contract describes the JSON output of sq commands. Both the CLI
// and the release tooling use the same models and JSON Schema renderer.
package contract

import (
	"fmt"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source/metadata"
)

// Contract is one entry in the JSON Schema catalog.
type Contract struct {
	Command     string
	Mode        string
	Title       string
	Description string
	root        model
}

// Path returns the schema's path relative to its collection.
func (c Contract) Path() string {
	path := strings.ReplaceAll(c.Command, " ", "/")
	if c.Mode != "" {
		path += "--" + c.Mode
	}
	return "cmd/" + path + ".schema.json"
}

// All returns the contracts in catalog order.
func All() []Contract {
	drv := modelOf[driver.Metadata]("Driver", "A database or document driver available to sq.").
		withExamples(exampleCSVDriver()).
		withPropertyExamples(propertyExamples{
			"type":         {"postgres", "sqlite3", "csv"},
			"default_port": {5432, 0},
		})
	driverList := rootOf[[]driver.Metadata](drv).withMetadataExample(exampleDriverList)
	return append([]Contract{
		{"driver ls", "", "sq driver ls --json", "Drivers available to sq.", driverList},
	}, inspectContracts()...)
}

// Lookup selects the contract for a command path (without "sq") and mode.
// Single-output commands use an empty mode.
func Lookup(command, mode string) (Contract, error) {
	for _, c := range All() {
		if c.Command == command && c.Mode == mode {
			return c, nil
		}
	}
	return Contract{}, errz.Errorf("no JSON Schema for sq %s (mode %q)", command, mode)
}

type model struct {
	typ               reflect.Type
	propertyExamples  propertyExamples
	name, description string
	children          []model
	examples          []any
}

// A root expands inline. Only models used under $defs need public names.
func rootOf[T any](children ...model) model {
	return model{typ: reflect.TypeFor[T](), children: children}
}

func modelOf[T any](name, description string, children ...model) model {
	return model{typ: reflect.TypeFor[T](), name: name, description: description, children: children}
}

func inspectContracts() []Contract {
	column := modelOf[metadata.Column]("Column", "A column of a table or view.").
		withExamples(exampleColumn()).
		withPropertyExamples(propertyExamples{
			"base_type":     {"int4", "varchar", "numeric"},
			"column_type":   {"integer", "character varying", "numeric"},
			"default_value": {"now()", "nextval('actor_actor_id_seq'::regclass)"},
		})
	foreignKey := modelOf[metadata.ForeignKey]("ForeignKey",
		"A foreign key constraint that may reference the same table or another table.").
		withExamples(exampleForeignKey())
	table := modelOf[metadata.Table]("Table", "A table or view in a data source.",
		column,
		modelOf[metadata.CheckConstraint]("CheckConstraint", "A CHECK constraint on a table."),
		modelOf[metadata.Index]("Index", "An index on a table."),
		modelOf[metadata.Trigger]("Trigger", "A trigger associated with a table."),
		modelOf[metadata.UniqueConstraint]("UniqueConstraint",
			"A UNIQUE constraint on a table. Primary keys are reported separately."),
		modelOf[metadata.FKGroup]("ForeignKeyGroup", "The outgoing and incoming foreign keys of a table.", foreignKey)).
		withPropertyExamples(propertyExamples{
			"name_fq":       {"sakila.public.actor"},
			"table_type_db": {"BASE TABLE", "VIEW"},
		})
	sourceProperties := propertyExamples{
		"handle":  {"@sakila/pg"},
		"name_fq": {"sakila.public"},
	}
	catalogs := rootOf[[]catalogListing](
		modelOf[catalogListing]("Catalog", "A database catalog available on the source."),
	).withMetadataExample(exampleCatalogs)
	schemata := rootOf[[]schemaListing](
		modelOf[schemaListing]("Schema", "A database schema in the active catalog."),
	).withMetadataExample(exampleSchemata)
	return []Contract{
		{"inspect", "catalogs", "sq inspect @src --catalogs --json", "Catalogs available to a source.", catalogs},
		{
			"inspect", "dbprops", "sq inspect @src --dbprops --json", "Driver-specific database properties.",
			rootOf[map[string]any]().withMetadataExample(exampleDBProperties),
		},
		{
			"inspect", "overview", "sq inspect @src --overview --json", "Source metadata without tables.",
			rootOf[metadata.Source]().withPropertyExamples(sourceProperties).withMetadataExample(exampleOverview),
		},
		{"inspect", "schemata", "sq inspect @src --schemata --json", "Schemas in the active catalog.", schemata},
		{
			"inspect", "source", "sq inspect @src --json", "Source metadata including tables and views.",
			rootOf[metadata.Source](table).withPropertyExamples(sourceProperties).withMetadataExample(exampleSource),
		},
		{
			"inspect", "table", "sq inspect @src.table --json", "Table or view metadata.",
			table.withMetadataExample(exampleTable),
		},
	}
}

// A registry belongs to one schema. Separate commands can use the same
// definition name for different types.
type definitionRegistry map[reflect.Type]model

func (c Contract) definitions() (definitionRegistry, error) {
	reg := definitionRegistry{}
	for _, child := range c.root.children {
		if err := child.register(reg); err != nil {
			return nil, err
		}
	}
	if err := reg.validate(); err != nil {
		return nil, err
	}
	return reg, nil
}

func (m model) register(reg definitionRegistry) error {
	if prev, ok := reg[m.typ]; ok {
		if !reflect.DeepEqual(prev, m) {
			return errz.Errorf("conflicting models for %s", m.typ)
		}
		return nil
	}
	reg[m.typ] = m
	for _, child := range m.children {
		if err := child.register(reg); err != nil {
			return err
		}
	}
	return nil
}

var definitionName = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

// Check the whole registry before reflection. Invopop reuses an existing
// definition on a name match, which could silently conflate two types.
func (reg definitionRegistry) validate() error {
	names := make(map[string]reflect.Type, len(reg))
	for t, def := range reg {
		if !definitionName.MatchString(def.name) {
			return errz.Errorf("invalid definition name %q for %s: use PascalCase", def.name, t)
		}
		if strings.TrimSpace(def.description) == "" {
			return errz.Errorf("missing description for definition %s (%s)", def.name, t)
		}
		if prev, ok := names[def.name]; ok {
			return errz.Errorf("duplicate definition name %q for %s and %s", def.name, prev, t)
		}
		names[def.name] = t
	}
	return nil
}

func (reg definitionRegistry) warnUnused(used map[string]bool, warnings io.Writer) {
	var unused []string
	for _, def := range reg {
		if !used[def.name] {
			unused = append(unused, def.name)
		}
	}
	slices.Sort(unused)
	for _, name := range unused {
		fmt.Fprintf(warnings, "unused JSON Schema definition: %s\n", name)
	}
}
