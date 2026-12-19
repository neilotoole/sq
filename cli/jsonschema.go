package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/internal/outputschema"
	"github.com/neilotoole/sq/jsonschema"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/termz"
)

// Each tree has its own registrations. Building a command installs the flag,
// but only a schema request or catalog lookup builds the models and examples.
type schemaRegistry map[*cobra.Command]commandSchemas

type commandSchemas struct {
	contracts  func() []outputschema.Contract
	selectMode func(*cobra.Command, []string) (string, error)
}

func (s schemaRegistry) add(cmd *cobra.Command, contracts func() []outputschema.Contract,
	selectMode func(*cobra.Command, []string) (string, error),
) {
	cmd.Flags().Bool(flag.JSONSchema, false, flag.JSONSchemaUsage)
	s[cmd] = commandSchemas{contracts: contracts, selectMode: selectMode}
}

// Resolve names after Cobra has attached the command to its parents.
func (s schemaRegistry) contracts(cmd *cobra.Command) ([]outputschema.Contract, error) {
	reg, ok := s[cmd]
	if !ok {
		return nil, errz.Errorf("no JSON Schema registered for %s", cmd.CommandPath())
	}
	// A factory can return shared declarations. Bind the command on a copy.
	entries := slices.Clone(reg.contracts())
	if len(entries) == 0 {
		return nil, errz.Errorf("no output contracts for %s", cmd.CommandPath())
	}
	if reg.selectMode == nil && (len(entries) != 1 || entries[0].Mode != "") {
		return nil, errz.Errorf("%s needs a schema mode selector", cmd.CommandPath())
	}
	docs, err := outputFieldDocs()
	if err != nil {
		return nil, err
	}
	command := strings.TrimPrefix(cmd.CommandPath(), cmd.Root().CommandPath()+" ")
	seen := make(map[string]bool, len(entries))
	for i, entry := range entries {
		if seen[entry.Mode] {
			return nil, errz.Errorf("duplicate JSON Schema mode %q for %s", entry.Mode, cmd.CommandPath())
		}
		seen[entry.Mode] = true
		entries[i].Command = command
		entries[i].FieldDocs = docs
	}
	return entries, nil
}

// OutputContracts returns the CLI's JSON contracts in schema path order.
// Discovery builds the command tree without running commands or loading config.
func OutputContracts() ([]outputschema.Contract, error) {
	_, schemas := newCommandTree(&run.Run{Out: io.Discard, ErrOut: io.Discard})
	var all []outputschema.Contract
	for cmd := range schemas {
		entries, err := schemas.contracts(cmd)
		if err != nil {
			return nil, err
		}
		all = append(all, entries...)
	}
	slices.SortFunc(all, func(a, b outputschema.Contract) int {
		return strings.Compare(a.Path(), b.Path())
	})
	return all, nil
}

func (s schemaRegistry) lookup(cmd *cobra.Command, args []string) (outputschema.Contract, error) {
	var mode string
	if selectMode := s[cmd].selectMode; selectMode != nil {
		var err error
		if mode, err = selectMode(cmd, args); err != nil {
			return outputschema.Contract{}, err
		}
	}
	entries, err := s.contracts(cmd)
	if err != nil {
		return outputschema.Contract{}, err
	}
	for _, entry := range entries {
		if entry.Mode == mode {
			return entry, nil
		}
	}
	return outputschema.Contract{}, errz.Errorf("no JSON Schema for %s (mode %q)", cmd.CommandPath(), mode)
}

// tryJSONSchema must run before newRun: even loading config can upgrade it.
// A token is only a hint. Let Cobra distinguish flags from positional arguments,
// values of other flags, and an explicit --jsonschema=false.
func tryJSONSchema(stdout, stderr io.Writer, args []string) (handled bool, err error) {
	if len(args) == 0 || args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd {
		return false, nil
	}
	if !slices.ContainsFunc(args, func(arg string) bool {
		return arg == "--"+flag.JSONSchema || strings.HasPrefix(arg, "--"+flag.JSONSchema+"=")
	}) {
		return false, nil
	}

	root, schemas := newCommandTree(&run.Run{Out: stdout, ErrOut: stderr})
	var cmd *cobra.Command
	defer func() {
		if err != nil {
			printSchemaError(cmd, root.ErrOrStderr(), err)
		}
	}()
	args, err = commandArgs(root, args)
	if err != nil {
		return true, err
	}
	cmd, rest, err := root.Find(args)
	if err != nil {
		return true, errz.Err(err)
	}
	if err = cmd.ParseFlags(rest); err != nil {
		return true, errz.Err(err)
	}
	if !cmdFlagIsSetTrue(cmd, flag.JSONSchema) {
		return false, nil
	}
	if cmdFlagIsSetTrue(cmd, flag.Help) {
		return true, errz.Err(cmd.Help())
	}
	return true, schemas.write(cmd)
}

// write uses the command's validation rules without running its hooks.
// In particular, preRun would open input files and truncate --output.
func (s schemaRegistry) write(cmd *cobra.Command) error {
	args := cmd.Flags().Args()
	if err := cmd.ValidateArgs(args); err != nil {
		return errz.Err(err)
	}
	if err := cmd.ValidateRequiredFlags(); err != nil {
		return errz.Err(err)
	}
	if err := cmd.ValidateFlagGroups(); err != nil {
		return errz.Err(err)
	}
	if err := validateSchemaFlags(cmd); err != nil {
		return err
	}

	entry, err := s.lookup(cmd, args)
	if err != nil {
		return err
	}
	data, err := entry.Schema(jsonschema.Revision(), io.Discard)
	if err != nil {
		return err
	}
	out, pr := schemaOutput(cmd, cmd.OutOrStdout())
	if pr.Compact || !pr.IsMonochrome() {
		// jsoncolor walks the raw tokens in schema order. Buffer the result
		// so WriteTo detects short writes on both paths.
		var formatted bytes.Buffer
		if err = jsonw.WriteJSON(&formatted, pr, json.RawMessage(data)); err != nil {
			return err
		}
		data = formatted.Bytes()
	}
	_, err = bytes.NewReader(data).WriteTo(out)
	return errz.Wrap(err, "write JSON Schema")
}

// schemaOutput honors explicit formatting flags without loading configuration
// or starting the progress display.
func schemaOutput(cmd *cobra.Command, out io.Writer) (io.Writer, *output.Printing) {
	pr := output.NewPrinting()
	pr.Compact = cmdFlagIsSetTrue(cmd, OptCompact.Flag().Name)
	if !cmdFlagIsSetTrue(cmd, OptMonochrome.Flag().Name) && termz.IsColorTerminal(out) {
		return colorableWriter(out), pr
	}
	pr.EnableColor(false)
	return out, pr
}

func validateSchemaFlags(cmd *cobra.Command) error {
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)
	opts, err := getOptionsFromFlags(cmd.Flags(), reg)
	if err != nil {
		return err
	}
	for _, name := range flag.OutputFormatFlags {
		if name != flag.JSON && cmdFlagChanged(cmd, name) {
			return errz.Errorf("--%s is incompatible with --%s", name, flag.JSONSchema)
		}
	}
	if cmdFlagChanged(cmd, OptFormat.Flag().Name) && OptFormat.Get(opts) != format.JSON {
		return errz.Errorf("--%s requires JSON output", flag.JSONSchema)
	}
	if cmdFlagChanged(cmd, flag.FileOutput) {
		return errz.Errorf("--%s writes to stdout only, redirect stdout instead of using --%s",
			flag.JSONSchema, flag.FileOutput)
	}
	if cmdFlagChanged(cmd, flag.ActiveSchema) {
		_, _, err = parseActiveSchemaFlag(cmd)
	}
	return err
}

// Schema errors also bypass writer setup, which depends on the active config.
func printSchemaError(cmd *cobra.Command, out io.Writer, err error) {
	name := OptErrorFormat.Flag().Name
	if cmdFlagChanged(cmd, name) && cmd.Flag(name).Value.String() == format.Text.String() {
		pr := output.NewPrinting()
		pr.EnableColor(false)
		stack := cmdFlagIsSetTrue(cmd, OptErrorStack.Flag().Name)
		tablew.NewErrorWriter(out, pr, stack, false).Error(err, humanizeError(err))
		return
	}
	out, pr := schemaOutput(cmd, out)
	jsonw.NewErrorWriter(lg.Discard(), out, pr).Error(err, humanizeError(err))
}
