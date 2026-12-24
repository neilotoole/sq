package cli

import (
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/jsonschema"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
)

// A filtered response uses the same keys and paths as the full inventory.
type helpInventory struct {
	// JSONSchema identifies the full collection. Retrieve a global schema with sq jsonschema NAME.
	JSONSchema buildinfo.JSONSchema `json:"jsonschema"`
	// Commands maps command paths to command details. Keys omit the leading "sq",
	// as in "driver ls". The key "sq" describes implicit SLQ queries.
	Commands map[string]helpCommand `json:"commands"`
}

type helpCommand struct { //nolint:govet // Preserve the reading order of the help document.
	// Name is the last component of the command path.
	Name string `json:"name"`
	// Path lists the command and subcommand names after sq. The root path is an empty array.
	Path []string `json:"path"`
	// Summary is a one-line description.
	Summary string `json:"summary"`
	// Description provides additional usage details.
	Description string `json:"description,omitempty"`
	// Usage shows the command syntax.
	Usage string `json:"usage"`
	// Runnable indicates that this command can perform an operation without selecting a subcommand.
	Runnable bool `json:"runnable"`
	// Parent is the path of the enclosing command. Only subcommands have a parent.
	Parent string `json:"parent,omitempty"`
	// Subcommands lists the canonical paths of direct children.
	Subcommands []string `json:"subcommands"`
	// Aliases are alternative spellings for the last path component.
	Aliases []string `json:"aliases,omitempty"`
	// Deprecated gives migration advice for a deprecated command.
	Deprecated string `json:"deprecated,omitempty"`
	// Documentation links to the command reference on sq.io.
	Documentation string `json:"documentation,omitempty"`
	// Arguments describes positional arguments in order.
	Arguments []helpArgument `json:"arguments,omitempty"`
	// Flags maps long flag names without leading hyphens to flag details.
	Flags map[string]helpFlag `json:"flags"`
	// Modes maps output modes to their selectors and JSON Schemas. The key "default"
	// denotes the unnamed mode and can appear alongside named modes.
	Modes map[string]helpMode `json:"modes,omitempty"`
	// Examples contains the command's example invocations and explanatory text.
	Examples string `json:"examples,omitempty"`
}

type helpArgument struct {
	// Name identifies the argument in this command.
	Name string `json:"name"`
	// Description explains the argument and any conditional requirements.
	Description string `json:"description"`
	// Forms lists alternative ways to supply this argument.
	Forms []argumentForm `json:"forms,omitempty"`
	// Required indicates whether the argument is always required.
	Required bool `json:"required"`
	// Repeated indicates that multiple arguments are allowed.
	Repeated bool `json:"repeated,omitempty"`
}

type argumentForm struct {
	// Name identifies the form used for mode selection.
	Name string `json:"name"`
	// Syntax shows how to write the argument.
	Syntax string `json:"syntax"`
	// Description explains the effect of this form.
	Description string `json:"description"`
}

type helpFlag struct { //nolint:govet // Keep related fields together.
	// Short is the one-letter alias without a leading hyphen.
	Short string `json:"short,omitempty"`
	// Type identifies the parsed flag value type.
	Type string `json:"type"`
	// Summary is the flag's usage text.
	Summary string `json:"summary"`
	// Description gives additional details about using this flag.
	Description string `json:"description,omitempty"`
	// Default is the declared default before applying user configuration.
	Default any `json:"default"`
	// NoOptDefault is the value used when the flag appears without an argument.
	NoOptDefault string `json:"no_value_default,omitempty"`
	// Required indicates whether this flag must be supplied.
	Required bool `json:"required"`
	// Repeated indicates that the flag can collect multiple values.
	Repeated bool `json:"repeated,omitempty"`
	// Inherited indicates whether the flag was declared by an ancestor.
	Inherited bool `json:"inherited"`
	// ConfigKey is the corresponding configuration option.
	ConfigKey string `json:"config_key,omitempty"`
	// SupportedValues lists documented choices for flags with a fixed selection.
	SupportedValues []string `json:"supported_values,omitempty"`
	// ConflictsWith lists flags that cannot be supplied alongside this one.
	ConflictsWith []string `json:"conflicts_with,omitempty"`
	// Deprecated gives migration advice.
	Deprecated string `json:"deprecated,omitempty"`
}

type helpMode struct {
	// Argument identifies the compatible positional argument form.
	Argument string `json:"argument,omitempty"`
	// Flag selects the mode when enabled. Omitted for a positional or default mode.
	Flag string `json:"flag,omitempty"`
	// JSONSchema is the canonical identifier of the schema returned by --jsonschema.
	JSONSchema string `json:"jsonschema"`
}

func commandKey(cmd *cobra.Command) string {
	return strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
}

func (reg commandRegistry) inventory(target *cobra.Command) (helpInventory, error) {
	opts := &options.Registry{}
	RegisterDefaultOpts(opts)
	result := helpInventory{
		JSONSchema: buildinfo.JSONSchemaFor(jsonschema.Revision()),
		Commands:   make(map[string]helpCommand),
	}
	var visit func(*cobra.Command) error
	visit = func(cmd *cobra.Command) error {
		info, err := reg.commandHelp(cmd, opts)
		if err != nil {
			return err
		}
		for _, child := range cmd.Commands() {
			if child.Hidden {
				continue
			}
			info.Subcommands = append(info.Subcommands, commandKey(child))
			if err := visit(child); err != nil {
				return err
			}
		}
		slices.Sort(info.Subcommands)
		result.Commands[commandKey(cmd)] = info
		return nil
	}
	err := visit(target)
	return result, err
}

// queryCommand supplies the flags accepted by bare queries in both help views.
func queryCommand(root *cobra.Command) *cobra.Command {
	for _, child := range root.Commands() {
		if child.Name() == "slq" {
			return child
		}
	}
	return root
}

func (reg commandRegistry) commandHelp(cmd *cobra.Command, opts *options.Registry) (helpCommand, error) {
	key := commandKey(cmd)
	info := helpCommand{
		Name: cmd.Name(), Path: strings.Fields(key), Summary: cmd.Short,
		Description: extendedDescription(cmd.Short, cmd.Long), Usage: cmd.UseLine(),
		Runnable:    cmd.Runnable() && cmd.Annotations["sq.group"] != "true",
		Subcommands: []string{}, Aliases: cmd.Aliases, Deprecated: cmd.Deprecated, Examples: strings.TrimSpace(cmd.Example),
		Arguments: reg.commandArguments(cmd),
	}
	if cmd.HasParent() && cmd.Parent().HasParent() {
		info.Parent = commandKey(cmd.Parent())
	}
	flagsFrom := cmd
	if !cmd.HasParent() {
		// Bare queries are dispatched to slq before flag parsing.
		info.Path = []string{}
		info.Runnable = true
		flagsFrom = queryCommand(cmd)
	}
	info.Flags = commandFlags(flagsFrom, opts)
	hasDocs := info.Runnable || key == "config keyring" || key == "config theme" || key == "completion"
	if hasDocs && !strings.HasPrefix(key, "db ") {
		info.Documentation = "https://sq.io/docs/cmd/" + strings.ReplaceAll(key, " ", "-")
	}
	if reg[cmd].contracts == nil || reg[cmd].global {
		return info, nil
	}
	entries, err := reg.contracts(cmd)
	if err != nil {
		return info, err
	}
	info.Modes = make(map[string]helpMode, len(entries))
	for _, entry := range entries {
		name := entry.Mode
		m := helpMode{JSONSchema: entry.URL(jsonschema.Revision())}
		if name == "" {
			name = "default"
		}
		for _, rule := range reg[cmd].modes {
			if rule.name == entry.Mode {
				m.Argument, m.Flag = rule.argument, rule.flag
			}
		}
		if entry.Mode != "" && m.Argument == "" && m.Flag == "" {
			return info, errz.Errorf("missing selector for %s %s", key, name)
		}
		info.Modes[name] = m
	}
	return info, nil
}
