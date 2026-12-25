package cli

import (
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/libsq/core/options"
)

const (
	annotationDescription = "sq.description"
	annotationValues      = "sq.supported-values"
	annotationConfigKey   = "sq.config-key"
	// Cobra records each mutually exclusive group as space-separated flag names.
	annotationExclusive = "cobra_annotation_mutually_exclusive"
)

// setFlagDescription supplements the short usage text without changing text help.
func setFlagDescription(cmd *cobra.Command, name, description string) {
	panicOn(cmd.Flags().SetAnnotation(name, annotationDescription, []string{description}))
}

// Only use this for static lists. Help must never call a live completer.
func setFlagSupportedValues(cmd *cobra.Command, name string, values ...string) {
	set := cmd.Flags()
	if cmd.PersistentFlags().Lookup(name) != nil {
		set = cmd.PersistentFlags()
	}
	panicOn(set.SetAnnotation(name, annotationValues, values))
	panicOn(cmd.RegisterFlagCompletionFunc(name, completeStrings(values...)))
}

func flagDefault(f *pflag.Flag) any {
	switch f.Value.Type() {
	case "stringArray", "stringSlice":
		if f.DefValue == "[]" {
			return []string{}
		}
	case "bool":
		if v, err := strconv.ParseBool(f.DefValue); err == nil {
			return v
		}
	case "int", "int32", "int64", "uint", "uint32", "uint64":
		if v, err := strconv.ParseInt(f.DefValue, 10, 64); err == nil {
			return v
		}
	}
	return f.DefValue
}

func flagDetails(f *pflag.Flag, inherited bool, opts *options.Registry) helpFlag {
	info := helpFlag{
		Short: f.Shorthand, Summary: f.Usage, Type: f.Value.Type(), Default: flagDefault(f), Inherited: inherited,
		Deprecated: f.Deprecated, SupportedValues: f.Annotations[annotationValues],
		Required:     slices.Contains(f.Annotations[cobra.BashCompOneRequiredFlag], "true"),
		NoOptDefault: f.NoOptDefVal,
	}
	switch info.Type {
	case "bool":
		info.Type = "boolean"
	case "int", "int32", "int64", "uint", "uint32", "uint64":
		info.Type = "integer"
	case "stringArray", "stringSlice":
		info.Repeated = true
	}
	if keys := f.Annotations[annotationConfigKey]; len(keys) > 0 {
		info.ConfigKey = keys[0]
		if opt := opts.Get(keys[0]); opt != nil && !opt.Flag().Invert {
			info.Description = extendedDescription(info.Summary, opt.Help())
		}
	}
	if f.Name == flag.NoRedact {
		info.Deprecated = "Use --reveal instead."
	}
	if descriptions := f.Annotations[annotationDescription]; len(descriptions) > 0 {
		info.Description = descriptions[0]
	}
	for _, group := range f.Annotations[annotationExclusive] {
		for _, name := range strings.Fields(group) {
			if name != f.Name && !slices.Contains(info.ConflictsWith, name) {
				info.ConflictsWith = append(info.ConflictsWith, name)
			}
		}
	}
	slices.Sort(info.ConflictsWith)
	return info
}

func extendedDescription(short, long string) string {
	long = strings.TrimSpace(long)
	if strings.TrimSuffix(short, ".") == strings.TrimSuffix(long, ".") {
		return ""
	}
	return long
}

func commandFlags(cmd *cobra.Command, opts *options.Registry) map[string]helpFlag {
	flags := map[string]helpFlag{}
	visit := func(set *pflag.FlagSet, inherited bool) {
		set.VisitAll(func(f *pflag.Flag) {
			if !f.Hidden {
				flags[f.Name] = flagDetails(f, inherited, opts)
			}
		})
	}
	visit(cmd.LocalFlags(), false)
	visit(cmd.InheritedFlags(), true)
	if _, ok := flags[flag.JSONSchema]; ok {
		for _, name := range schemaConflicts() {
			if _, present := flags[name]; present {
				addFlagConflict(flags, name, flag.JSONSchema)
				addFlagConflict(flags, flag.JSONSchema, name)
			}
		}
	}
	return flags
}

func addFlagConflict(flags map[string]helpFlag, name, other string) {
	info := flags[name]
	if i, found := slices.BinarySearch(info.ConflictsWith, other); !found {
		info.ConflictsWith = slices.Insert(info.ConflictsWith, i, other)
		flags[name] = info
	}
}
