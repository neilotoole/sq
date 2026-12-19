package main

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

// A definition supplies the public name and description of a type in $defs.
// Each schema embeds its own copy of the definitions it uses.
type definition struct {
	name, description string
}

type definitionRegistry map[reflect.Type]definition

var definitions = definitionRegistry{
	reflect.TypeFor[catalogListing](): {
		name:        "Catalog",
		description: "A database catalog available on the source.",
	},
	reflect.TypeFor[metadata.CheckConstraint](): {
		name:        "CheckConstraint",
		description: "A CHECK constraint on a table.",
	},
	reflect.TypeFor[metadata.Column](): {
		name:        "Column",
		description: "A column of a table or view.",
	},
	reflect.TypeFor[driver.Metadata](): {
		name:        "Driver",
		description: "A database or document driver available to sq.",
	},
	reflect.TypeFor[metadata.ForeignKey](): {
		name:        "ForeignKey",
		description: "A foreign key constraint that may reference the same table or another table.",
	},
	reflect.TypeFor[metadata.FKGroup](): {
		name:        "ForeignKeyGroup",
		description: "The outgoing and incoming foreign keys of a table.",
	},
	reflect.TypeFor[metadata.Index](): {
		name:        "Index",
		description: "An index on a table.",
	},
	reflect.TypeFor[schemaListing](): {
		name:        "Schema",
		description: "A database schema in the active catalog.",
	},
	reflect.TypeFor[metadata.Table](): {
		name:        "Table",
		description: "A table or view in a data source.",
	},
	reflect.TypeFor[metadata.Trigger](): {
		name:        "Trigger",
		description: "A trigger associated with a table.",
	},
	reflect.TypeFor[metadata.UniqueConstraint](): {
		name:        "UniqueConstraint",
		description: "A UNIQUE constraint on a table. Primary keys are reported separately.",
	},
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
