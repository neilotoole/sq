package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/output/tablew"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/internal/outputschema"
	"github.com/neilotoole/sq/jsonschema"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/termz"
)

// Resolve names after Cobra has attached the command to its parents.
func (s commandRegistry) contracts(cmd *cobra.Command) ([]outputschema.Contract, error) {
	reg, ok := s[cmd]
	if !ok || reg.contracts == nil {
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
		if reg.global {
			entries[i].Global = cmd.Name()
		} else {
			entries[i].Command = command
		}
		entries[i].FieldDocs = docs
	}
	return entries, nil
}

// OutputContracts returns command and global schemas in catalog path order.
// Discovery builds the command tree without running commands or loading config.
func OutputContracts() ([]outputschema.Contract, error) {
	_, schemas := newCommandTree(&run.Run{Out: io.Discard, ErrOut: io.Discard})
	var all []outputschema.Contract
	for cmd, meta := range schemas {
		if meta.contracts == nil {
			continue
		}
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

func (s commandRegistry) lookup(cmd *cobra.Command, args []string) (outputschema.Contract, error) {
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

const schemaPositionHint = "place --jsonschema after the full command path of a supported command"

// tryDiscovery must run before initRun: even loading config can upgrade it.
// A token is only a hint. Let Cobra distinguish flags from positional arguments,
// values of other flags, and an explicit --jsonschema=false.
func tryDiscovery(stdout, stderr io.Writer, args []string) (handled bool, err error) {
	if len(args) == 0 || args[0] == cobra.ShellCompRequestCmd || args[0] == cobra.ShellCompNoDescRequestCmd {
		return false, nil
	}
	schemaToken := slices.ContainsFunc(args, func(arg string) bool {
		return arg == "--"+flag.JSONSchema || strings.HasPrefix(arg, "--"+flag.JSONSchema+"=")
	})
	helpToken := slices.Contains(args, "help")
	if !schemaToken && !helpToken && !slices.Contains(args, "jsonschema") {
		return false, nil
	}

	ru := &run.Run{Stdout: stdout, ErrOut: stderr}
	root, schemas := newCommandTree(ru)
	help := captureHelp(root, ru)
	var cmd *cobra.Command
	defer func() {
		if !handled {
			return
		}
		if err == nil && help.Len() > 0 {
			err = writeTextHelp(cmd, ru, help.String())
		}
		if outErr := outWriteErr(ru, root); outErr != nil && err == nil {
			err = errz.Wrap(outErr, "write output")
		}
		if err != nil && !IsStdoutBrokenPipe(err) {
			err = commandExitError(cmd, err)
			printSchemaError(cmd, root.ErrOrStderr(), err)
		}
	}()
	args = normalizeLeadingShortFlags(root, args)
	args, cmd, err = prepareArgs(root, args)
	if err != nil {
		if !schemas.discoveryOnError(cmd, args) {
			return false, nil
		}
		return true, err
	}
	cmd, rest, err := root.Find(args)
	if err != nil {
		if !schemas.discoveryOnError(cmd, args) {
			return false, nil
		}
		return true, errz.Err(err)
	}
	global := schemas[cmd].global
	group := cmd.Parent() == root && cmd.Name() == "jsonschema"
	if cmd.Name() != "help" && !schemaToken && !global && !group {
		return false, nil
	}
	if err = cmd.ParseFlags(rest); err != nil {
		if !schemas.discoveryOnError(cmd, rest) {
			return false, nil
		}
		if unknown, ok := errors.AsType[*pflag.NotExistError](err); ok && unknown.GetSpecifiedName() == flag.JSONSchema {
			return true, errz.Wrap(err, schemaPositionHint)
		}
		return true, errz.Err(err)
	}
	if cmdFlagChanged(cmd, flag.JSONSchema) {
		if err = checkSchemaFlagPosition(cmd, args, len(args)-len(rest)); err != nil {
			return true, err
		}
	}
	if cmd.Name() == "help" && !cmdFlagIsSetTrue(cmd, flag.JSONSchema) &&
		(wantsJSONHelp(cmd) || cmdFlagChanged(cmd, OptErrorFormat.Flag().Name)) {
		return true, schemas.writeHelp(cmd)
	}
	if group {
		if !cmdFlagIsSetTrue(cmd, flag.Help) {
			if err = cmd.ValidateArgs(cmd.Flags().Args()); err != nil {
				return true, errz.Err(err)
			}
		}
		return true, errz.Err(cmd.Help())
	}
	if !global && !cmdFlagIsSetTrue(cmd, flag.JSONSchema) {
		return false, nil
	}
	if cmdFlagIsSetTrue(cmd, flag.Help) {
		return true, errz.Err(cmd.Help())
	}
	return true, schemas.write(cmd)
}

// discoveryOnError decides who reports a parse failure. Parsing may have
// stopped before --jsonschema, so a possible preview must still bypass initRun.
// The last --jsonschema value wins. Skip other flags' values and stop at --.
func (s commandRegistry) discoveryOnError(cmd *cobra.Command, args []string) bool {
	if cmd.Name() == "help" || cmd.Name() == "jsonschema" || s[cmd].global {
		return true
	}
	const name = "--" + flag.JSONSchema
	var enabled bool
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--":
			return enabled
		case name:
			enabled = true
			continue
		}
		if v, ok := strings.CutPrefix(arg, name+"="); ok {
			var err error
			if enabled, err = strconv.ParseBool(v); err != nil {
				// A malformed preview flag fails even if a later flag disables it.
				return true
			}
			continue
		}
		if flagArgCount(cmd.Flags(), arg) == 2 {
			i++
		}
	}
	return enabled
}

// Cobra's Find removes the command path before parsing flags. An unknown
// --jsonschema on the root can consume "driver" as its value and resolve
// "driver ls" to the unrelated top-level "ls". Count the command words in
// the original argv, letting pflag distinguish flag values and the -- marker.
// ParseAll visits flags without setting their values a second time.
func checkSchemaFlagPosition(cmd *cobra.Command, args []string, pathLen int) error {
	fs := pflag.NewFlagSet(cmd.Name(), pflag.ContinueOnError)
	fs.AddFlagSet(cmd.Flags())
	return errz.Err(fs.ParseAll(args, func(f *pflag.Flag, _ string) error {
		if f.Name == flag.JSONSchema && fs.NArg() < pathLen {
			return errz.New(schemaPositionHint)
		}
		return nil
	}))
}

// write uses the command's validation rules without running its hooks.
// In particular, preRun would open input files and truncate --output.
func (s commandRegistry) write(cmd *cobra.Command) error {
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
	out, pr, err := schemaOutput(cmd, cmd.OutOrStdout())
	if err != nil {
		return err
	}
	if pr.Compact || !pr.IsMonochrome() {
		err = writeDiscoveryJSON(out, pr, json.RawMessage(data))
	} else {
		_, err = bytes.NewReader(data).WriteTo(out)
	}
	return errz.Wrap(err, "write JSON Schema")
}

// writeDiscoveryJSON buffers formatted help and schemas so WriteTo detects
// short writes even when the color writer bypasses the command's errRecorder.
func writeDiscoveryJSON(out io.Writer, pr *output.Printing, v any) error {
	var buf bytes.Buffer
	if err := jsonw.WriteJSON(&buf, pr, v); err != nil {
		return err
	}
	_, err := buf.WriteTo(out)
	return errz.Err(err)
}

// schemaOutput honors explicit formatting flags, and --theme, without
// loading configuration or starting the progress display. It returns an
// error if --theme names a theme that can't be loaded; the writer and
// Printing are usable regardless, with the default theme.
func schemaOutput(cmd *cobra.Command, out io.Writer) (io.Writer, *output.Printing, error) {
	pr := output.NewPrinting()
	pr.Compact = cmdFlagIsSetTrue(cmd, OptCompact.Flag().Name)
	// Terminal detection and Windows color support require the original file.
	terminal := out
	if rec, ok := out.(*errRecorder); ok {
		terminal = rec.w
	}
	color := !cmdFlagIsSetTrue(cmd, OptMonochrome.Flag().Name) && termz.IsColorTerminal(terminal)
	palette, err := discoveryTheme(cmd, terminal, color)
	if !color {
		pr.EnableColor(false)
		return out, pr.Scoped(theme.ScopeJSON), err
	}
	if palette != nil {
		pr.SetTheme(palette)
	}
	return colorableWriter(terminal), pr.Scoped(theme.ScopeJSON), err
}

// schemaConflicts enumerates unconditional conflicts for validation and help.
// --format is conditional because --format=json is valid.
func schemaConflicts() []string {
	names := []string{flag.FileOutput}
	for _, name := range flag.OutputFormatFlags {
		if name != flag.JSON {
			names = append(names, name)
		}
	}
	return names
}

func discoveryOptions(cmd *cobra.Command) (options.Options, error) {
	reg := &options.Registry{}
	RegisterDefaultOpts(reg)
	return getOptionsFromFlags(cmd.Flags(), reg)
}

func validateSchemaFlags(cmd *cobra.Command) error {
	opts, err := discoveryOptions(cmd)
	if err != nil {
		return err
	}
	for _, name := range schemaConflicts() {
		if cmdFlagChanged(cmd, name) {
			if name == flag.FileOutput {
				return errz.Errorf("--%s writes to stdout only, redirect stdout instead of using --%s",
					flag.JSONSchema, flag.FileOutput)
			}
			return errz.Errorf("--%s is incompatible with --%s", name, flag.JSONSchema)
		}
	}
	if cmdFlagChanged(cmd, OptFormat.Flag().Name) && OptFormat.Get(opts) != format.JSON {
		return errz.Errorf("--%s requires JSON output", flag.JSONSchema)
	}
	if cmdFlagChanged(cmd, flag.ActiveSchema) {
		_, _, err = parseActiveSchemaFlag(cmd)
	}
	return err
}

// Check the parsed value in isolation. Another option may have caused the
// error, and the legacy "table" spelling also selects text.
func isTextFormat(f *pflag.Flag) bool {
	var fm format.Format
	return fm.UnmarshalText([]byte(f.Value.String())) == nil && fm == format.Text
}

// Schema errors also bypass writer setup, which depends on the active config.
func printSchemaError(cmd *cobra.Command, out io.Writer, err error) {
	// A flag error can reach discovery before ordinary text help falls
	// through to the normal command path. Keep its usual text diagnostics.
	var text bool
	if name := OptErrorFormat.Flag().Name; cmdFlagChanged(cmd, name) {
		text = isTextFormat(cmd.Flag(name))
	} else if cmd != nil && cmd.Name() == "help" {
		text = !cmdFlagIsSetTrue(cmd, flag.JSONSchema) && !cmdFlagIsSetTrue(cmd, flag.JSON) &&
			isTextFormat(cmd.Flag(OptFormat.Flag().Name))
	}
	if text {
		pr := output.NewPrinting()
		pr.EnableColor(false)
		stack := cmdFlagIsSetTrue(cmd, OptErrorStack.Flag().Name)
		tablew.NewErrorWriter(out, pr, stack, false).Error(err, humanizeError(err))
		return
	}
	// A --theme that can't be loaded is the error being printed, or will be
	// reported by the command; print this one with the default theme.
	out, pr, _ := schemaOutput(cmd, out)
	pr.Verbose = cmdFlagIsSetTrue(cmd, OptVerbose.Flag().Name)
	jsonw.NewErrorWriter(lg.Discard(), out, pr).Error(err, humanizeError(err))
}
