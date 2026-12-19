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

// OutputContracts returns the JSON output contracts in catalog order.
// jsonschemer calls this directly without building a Cobra command tree.
func OutputContracts() []outputschema.Contract {
	return append([]outputschema.Contract{driverListContract()}, inspectContracts()...)
}

func lookupOutputContract(command, mode string) (outputschema.Contract, error) {
	for _, c := range OutputContracts() {
		if c.Command == command && c.Mode == mode {
			return c, nil
		}
	}
	return outputschema.Contract{}, errz.Errorf("no JSON Schema for sq %s (mode %q)", command, mode)
}

// Each command tree owns its selectors. A nil selector means the command
// always produces the same shape of JSON.
type schemaSelectors map[*cobra.Command]func(*cobra.Command, []string) (string, error)

func (s schemaSelectors) add(cmd *cobra.Command, selectMode func(*cobra.Command, []string) (string, error)) {
	cmd.Flags().Bool(flag.JSONSchema, false, flag.JSONSchemaUsage)
	s[cmd] = selectMode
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

	root, selectors := newCommandTree(&run.Run{Out: stdout, ErrOut: stderr})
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
	return true, selectors.write(cmd)
}

// write uses the command's validation rules without running its hooks.
// In particular, preRun would open input files and truncate --output.
func (s schemaSelectors) write(cmd *cobra.Command) error {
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

	selectMode, ok := s[cmd]
	if !ok {
		return errz.Errorf("no JSON Schema registered for %s", cmd.CommandPath())
	}
	var mode string
	if selectMode != nil {
		var err error
		if mode, err = selectMode(cmd, args); err != nil {
			return err
		}
	}
	command := strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
	entry, err := lookupOutputContract(command, mode)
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
