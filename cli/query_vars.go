package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/stringz"
)

// This file implements the flags that set a query's variables: --arg, whose
// value is a string, and --argjson, whose value is JSON.

// queryVarFlags holds the names of the flags that set a query variable.
var queryVarFlags = []string{flag.Arg, flag.ArgJSON}

// isQueryVarFlag reports whether arg is a flag that sets a query variable,
// with its name and value in the args that follow, as in "--arg name TOM".
func isQueryVarFlag(arg string) bool {
	name, ok := strings.CutPrefix(arg, "--")
	return ok && slices.Contains(queryVarFlags, name)
}

// isJoinedQueryVarFlag reports whether arg is a flag that sets a query
// variable, and its value, as in "--arg=name:TOM".
func isJoinedQueryVarFlag(arg string) bool {
	flg, _, ok := strings.Cut(arg, "=")
	return ok && isQueryVarFlag(flg)
}

// queryVar is a query variable that a flag sets.
type queryVar struct {
	// flag is the name of the flag, without the leading dashes.
	flag string

	// binding is the variable's name and value, as in "name:value".
	binding string
}

// queryVarFlagValue is the value of a flag in queryVarFlags. Such flags share
// vars, which has their occurrences in command-line order: pflag doesn't
// record the order of one flag's values relative to another's.
type queryVarFlagValue struct {
	pflag.Value
	vars *[]queryVar
	flag string
}

// Set implements pflag.Value.
func (v *queryVarFlagValue) Set(s string) error {
	if err := v.Value.Set(s); err != nil {
		return errz.Err(err)
	}
	*v.vars = append(*v.vars, queryVar{flag: v.flag, binding: s})
	return nil
}

// addQueryVarFlags adds the flags in queryVarFlags to cmd.
func addQueryVarFlags(cmd *cobra.Command) {
	vars := &[]queryVar{}
	cmd.Flags().StringArray(flag.Arg, nil, flag.ArgUsage)
	cmd.Flags().StringArray(flag.ArgJSON, nil, flag.ArgJSONUsage)
	for _, name := range queryVarFlags {
		f := cmd.Flags().Lookup(name)
		f.Value = &queryVarFlagValue{Value: f.Value, vars: vars, flag: name}

		// The value is a free-form variable name (and then a literal value),
		// so there's nothing to suggest; register completeNone to at least
		// suppress cobra's default filename completion.
		panicOn(cmd.RegisterFlagCompletionFunc(name, completeNone))
	}
}

// queryVarValues returns the query variables that cmd's --arg and --argjson
// flags set, in the form that libsq.QueryContext.Args expects. For example:
//
//	sq --arg name TOM --argjson id 38 '.actor | where(.first_name == $name && .actor_id == $id)'
//
// If more than one flag sets the same variable, the first one wins, as in jq.
// See preprocessFlagArgVars.
func queryVarValues(cmd *cobra.Command) (map[string]any, error) {
	f := cmd.Flags().Lookup(flag.Arg)
	if f == nil {
		return nil, nil //nolint:nilnil
	}
	// The flags share vars, so either flag's value has them all.
	flagVal, ok := f.Value.(*queryVarFlagValue)
	if !ok || len(*flagVal.vars) == 0 {
		return nil, nil //nolint:nilnil
	}

	vals := map[string]any{}
	for _, qv := range *flagVal.vars {
		name, text, ok := strings.Cut(qv.binding, ":")
		if !ok || name == "" {
			return nil, errz.Errorf("invalid --%s value", qv.flag)
		}

		// Check the value even if it's not used, as jq does.
		var val any = text
		if qv.flag == flag.ArgJSON {
			// Without a name, as in --argjson '"a:b"', the start of the value is
			// where the name should be, so don't include it in the error.
			if err := stringz.ValidIdent(name); err != nil {
				return nil, errz.Errorf("invalid --%s key", qv.flag)
			}
			var err error
			if val, err = parseArgJSON(text); err != nil {
				return nil, errz.Wrapf(err, "invalid --%s value for $%s", qv.flag, name)
			}
		}

		if _, exists := vals[name]; exists {
			lg.From(cmd).Warn("Query variable set more than once; using first value.", "arg", name)
			continue
		}
		vals[name] = val
	}
	return vals, nil
}

// parseArgJSON returns the value of text, a JSON number, boolean, null or
// string, as a json.Number, bool, nil or string. A number keeps its text, and
// so all of its digits. The error doesn't include any of text, which can be
// sensitive.
func parseArgJSON(text string) (any, error) {
	// The json package accepts malformed UTF-8 in a string, and changes it.
	if !utf8.ValidString(text) || !json.Valid([]byte(text)) {
		return nil, errz.New("not valid JSON")
	}

	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil, errz.New("not valid JSON")
	}
	switch val.(type) {
	case []any:
		return nil, errz.New("a JSON array isn't supported")
	case map[string]any:
		return nil, errz.New("a JSON object isn't supported")
	default:
		return val, nil
	}
}

// preprocessFlagArgVars rewrites "--arg name value" as "--arg name:value", and
// likewise for --argjson, before cobra parses the query flags. cmd is the root
// command for an implicit query, or slq when the user named it explicitly.
// Completion keeps the flag with an empty value so Cobra diagnostics cannot
// expose the binding. The word being completed cannot finish a binding.
func preprocessFlagArgVars(cmd *cobra.Command, args []string, completing bool) ([]string, error) {
	if !slices.ContainsFunc(args, func(arg string) bool {
		return isQueryVarFlag(arg) || completing && isJoinedQueryVarFlag(arg)
	}) {
		return args, nil
	}

	var word string
	if completing {
		args, word = args[:len(args)-1], args[len(args)-1]
	}
	var firstErr error
	rez := make([]string, 0, len(args)+1)
	for i := 0; i < len(args); {
		arg := args[i]
		switch {
		case arg == "--":
			rez = append(rez, args[i:]...)
			if completing {
				rez = append(rez, word)
			}
			return rez, firstErr
		case completing && isJoinedQueryVarFlag(arg):
			rez = append(rez, emptyBinding(arg))
			i++
		case isQueryVarFlag(arg):
			n := leadingFlagArgCount(cmd.Flags(), args[i:])
			if completing {
				rez = append(rez, emptyBinding(arg))
				if i+n > len(args) {
					// Complete the free-form binding, even when the
					// unfinished word looks like a flag or source.
					return rez, firstErr
				}
				i += n
				continue
			}

			// A joined name:value already fits in one flag value.
			if n == 2 {
				rez = append(rez, args[i:i+2]...)
				i += 2
				continue
			}

			val, err := extractFlagArgsSingleArg(args[i:])
			if err != nil {
				// Skip the invalid binding, including its value, but keep
				// scanning for bootstrap flags such as --config.
				if firstErr == nil {
					firstErr = err
				}
			} else {
				rez = append(rez, arg, val)
			}
			i += 3
		default:
			// Another flag's value can itself be "--arg" or "--".
			n := 1
			if i+1 < len(args) && flagArgCount(cmd.Flags(), arg) == 2 {
				n++
			}
			rez = append(rez, args[i:i+n]...)
			i += n
		}
	}

	if completing {
		if isJoinedQueryVarFlag(word) {
			word = emptyBinding(word)
		}
		rez = append(rez, word)
	}
	return rez, firstErr
}

// emptyBinding returns the flag of arg, such as "--arg" or "--arg=name:TOM",
// with an empty value, as in "--arg=".
func emptyBinding(arg string) string {
	flg, _, _ := strings.Cut(arg, "=")
	return flg + "="
}

// args will look like ["--arg", "key", "value", "--other-flag"].
// The function will return "key:value".
// See preprocessFlagArgVars.
func extractFlagArgsSingleArg(args []string) (string, error) {
	if len(args) < 3 {
		return "", errz.Errorf("invalid %s flag: must be '%s key value'", strings.TrimPrefix(args[0], "--"), args[0])
	}

	if err := stringz.ValidIdent(args[1]); err != nil {
		return "", errz.Errorf("invalid %s key: %s", args[0], args[1])
	}

	return args[1] + ":" + args[2], nil
}
