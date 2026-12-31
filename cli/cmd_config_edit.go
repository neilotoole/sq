package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/shelleditor"

	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz"
	"github.com/neilotoole/sq/libsq/core/ioz/scannerz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/location"
)

func newConfigEditCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:               "edit [@HANDLE]",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeHandle(1, true),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return execConfigEditOptions(cmd, args)
			}

			return execConfigEditSource(cmd, args)
		},
		Short: "Edit config in $EDITOR",
		Long: `Edit config or source options in the editor specified
in envar $SQ_EDITOR or $EDITOR.`,
		Example: `  # Edit default options
  $ sq config edit

  # Edit default options, but show additional help/context.
  $ sq config edit -v

  # Edit config for source @sakila/pg
  $ sq config edit @sakila/pg

  # Same as above, with additional help/context.
  $ sq config edit @sakila/pg -v

  # Use a different editor
  $ SQ_EDITOR=nano sq config edit`,
	}
	cmdMarkRequiresConfigLock(cmd)
	return cmd
}

// execConfigEditOptions edits the default options.
func execConfigEditOptions(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	ru, log := run.FromContext(ctx), lg.From(cmd)
	cfg := ru.Config
	cmdOpts, err := getOptionsFromCmd(cmd)
	if err != nil {
		return err
	}
	verbose := OptVerbose.Get(cmdOpts)

	optsText, err := getOptionsEditableText(ru.OptionsRegistry, ru.Config.Options, verbose)
	if err != nil {
		return err
	}
	before := []byte(config.SchemaDirectivePrefix + buildinfo.ConfigSchemaURL() + "#/$defs/Options\n" + optsText)

	ed := shelleditor.NewDefaultEditor(editorEnvs...)
	after, tmpFile, err := ed.LaunchTempFile("sq", ".yml", bytes.NewReader(before))
	if tmpFile != "" {
		defer func() {
			lg.WarnIfError(log, "Delete editor temp file", errz.Err(os.Remove(tmpFile)))
		}()
	}
	if err != nil {
		return errz.Wrap(err, "edit config")
	}

	if bytes.Equal(configEditBody(before), configEditBody(after)) {
		log.Debug("Edit config: no changes made")
		return nil
	}

	o := options.Options{}
	if err = ioz.UnmarshallYAML(after, &o); err != nil {
		return err
	}

	if o, err = ru.OptionsRegistry.Process(o); err != nil {
		return err
	}

	if OptTheme.IsSet(o) {
		// Warn about a missing or broken theme, but save anyway: the user
		// may be about to create the theme file.
		if _, err = newThemeLoader(ru).Load(OptTheme.Get(o)); err != nil {
			_, _ = fmt.Fprintf(ru.ErrOut, "sq: warning: %s\n", err)
		}
	}

	// TODO: if --verbose, show diff
	cfg.Options = o
	if err = ru.ConfigStore.Save(ctx, cfg); err != nil {
		return err
	}

	log.Debug("Edit config: changes saved", lga.Path, ru.ConfigStore.Location())
	return nil
}

// execConfigEditSource edits an individual source's config.
func execConfigEditSource(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	ru, log := run.FromContext(ctx), lg.From(cmd)
	cfg := ru.Config

	cmdOpts, err := getOptionsFromCmd(cmd)
	if err != nil {
		return err
	}
	verbose := OptVerbose.Get(cmdOpts)

	src, err := cfg.Collection.Get(args[0])
	if err != nil {
		return err
	}

	opts := ru.OptionsRegistry.Opts()
	opts = filterOptionsForSrc(src.Type(), opts...)
	srcReg := &options.Registry{}
	srcReg.Add(opts...)

	before, err := sourceEditableText(ctx, src, srcReg, ru.OptionsRegistry, verbose)
	if err != nil {
		return err
	}

	ed := shelleditor.NewDefaultEditor(editorEnvs...)
	fname := strings.ReplaceAll(src.Handle[1:], "/", "__")
	after, tmpFile, err := ed.LaunchTempFile(fname, ".yml", bytes.NewReader(before))
	if tmpFile != "" {
		defer func() {
			lg.WarnIfError(log, "Delete editor temp file", errz.Err(os.Remove(tmpFile)))
		}()
	}
	if err != nil {
		return errz.Wrapf(err, "edit config %s", src.Handle)
	}

	return applySourceEdit(ctx, ru, src, before, after)
}

// sourceEditableText returns the YAML text that sq config edit presents for
// src: the source's fields, followed by its options as rendered by
// getOptionsEditableText. An empty catalog or schema is rendered as a
// commented-out line, so that the user can see and set the field.
func sourceEditableText(ctx context.Context, src *source.Source, reg, allReg *options.Registry,
	verbose bool,
) ([]byte, error) {
	// The edited text is saved, so it must hold the location as it is.
	rec := src.Record(location.Loc.Reveal)
	rec.Options = nil

	// Catalog and Schema are tagged omitempty, so they're not rendered
	// when empty. Catalog, Schema and Options are the last fields of
	// source.Record that are written to YAML, so the commented-out lines
	// for the empty fields go at the end of the header.
	header, err := ioz.MarshalYAML(rec)
	if err != nil {
		return nil, err
	}

	sb := strings.Builder{}
	sb.WriteString(config.SchemaDirectivePrefix + buildinfo.ConfigSchemaURL() + "#/$defs/Source\n")
	sb.Write(header)
	if rec.Catalog == "" {
		sb.WriteString("#catalog: \n")
	}
	if rec.Schema == "" {
		sb.WriteString("#schema: \n")
	}
	sb.WriteString("options:\n")

	optionsText, err := getOptionsEditableText(reg, src.Options, verbose)
	if err != nil {
		return nil, err
	}

	// Options saved on the source that allReg has but reg doesn't don't apply
	// to it, such as another driver's. They're shown, so that saving an
	// unrelated edit keeps them; deleting a line removes the option. See #2150.
	if misplaced := misplacedOptionsText(reg, allReg, src.Options); misplaced != "" {
		optionsText = misplaced + "\n" + strings.TrimPrefix(optionsText, "\n")
	}

	// Add indentation
	sc := scannerz.NewScanner(ctx, strings.NewReader(optionsText))
	var line string
	for sc.Scan() {
		line = sc.Text()
		if line != "" {
			sb.WriteString("  ") // indent
		}
		sb.WriteString(line)
		sb.WriteRune('\n')
	}

	if err = sc.Err(); err != nil {
		return nil, errz.Err(err)
	}

	return []byte(sb.String()), nil
}

// parseEditedSource parses the text of a source edited with sq config edit.
// A catalog or schema that is only whitespace is treated as empty. Earlier
// versions of sq config edit saved an empty catalog and schema as a single
// space, which breaks SLQ queries on the source, so the next edit of such a
// source repairs it. The cost is that a catalog or schema whose name really
// is only whitespace, which DuckDB allows, can't be set this way: an edit
// clears it. A name with other characters is kept as is, spaces included.
func parseEditedSource(text []byte) (*source.Source, error) {
	// A decode error names the type, as in "Source.Handle", so decode into a
	// type that's named Source.
	type Source source.Record
	rec := &Source{}
	if err := ioz.UnmarshallYAML(text, rec); err != nil {
		return nil, err
	}
	src := (*source.Record)(rec).Source()

	if strings.TrimSpace(src.Catalog) == "" {
		src.Catalog = ""
	}
	if strings.TrimSpace(src.Schema) == "" {
		src.Schema = ""
	}
	return src, nil
}

// misplacedOptionsText returns the YAML lines, preceded by a comment, for the
// options in o that allReg has but reg doesn't, or empty if there are none.
// For a source, reg holds the options that apply to it (see
// filterOptionsForSrc), so these are options saved on the source that don't
// apply to it. Keys that allReg doesn't have, and null values, are left out:
// saving the config drops them anyway.
func misplacedOptionsText(reg, allReg *options.Registry, o options.Options) string {
	var keys []string
	for _, k := range o.Keys() {
		if o[k] != nil && reg.Get(k) == nil && allReg.Get(k) != nil {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return ""
	}

	sb := strings.Builder{}
	sb.WriteString("# These options don't apply to this source. Delete a line to remove the option.\n")
	for _, k := range keys {
		sb.WriteString(optionLine(k, o[k]))
	}
	return sb.String()
}

// optionLine returns the YAML line for option k with value v. A value that
// YAML would write across several lines, such as a string with newlines, is
// written as JSON on one line instead, which YAML reads back as the same value:
// a multi-line block in the template could absorb the lines that follow it.
func optionLine(k string, v any) string {
	if b, err := ioz.MarshalYAML(map[string]any{k: v}); err == nil && bytes.Count(b, []byte("\n")) == 1 {
		return string(b)
	}

	kb, err := json.Marshal(k)
	if err != nil {
		return fmt.Sprintf("%q: %q\n", k, fmt.Sprint(v))
	}
	vb, err := json.Marshal(v)
	if err != nil {
		vb, _ = json.Marshal(fmt.Sprint(v))
	}
	return string(kb) + ": " + string(vb) + "\n"
}

// applySourceEdit applies an edit of src, the source with the given handle,
// made with sq config edit: before is the text the editor opened with, and
// after is the edited text. The config is saved only if the edit is valid;
// see checkEditedSourceOptions.
func applySourceEdit(ctx context.Context, ru *run.Run, src *source.Source, before, after []byte) error {
	log := lg.FromContext(ctx)
	if bytes.Equal(configEditBody(before), configEditBody(after)) {
		log.Debug("Edit source config: no changes made", lga.Src, src.Handle)
		return nil
	}

	shown, err := parseEditedSource(before)
	if err != nil {
		return err
	}

	src2, err := parseEditedSource(after)
	if err != nil {
		return err
	}

	if err = checkEditedSourceOptions(ru.OptionsRegistry, src.Handle, shown, src2); err != nil {
		return err
	}

	if src2.Handle != src.Handle {
		log.Debug("Edit source config: attempting source rename",
			lga.From, src.Handle, lga.To, src2.Handle)

		if src, err = ru.Config.Collection.RenameSource(src.Handle, src2.Handle); err != nil {
			return err
		}
	}

	// TODO: Should validate the source here. For example, the MySQL driver
	// doesn't support the Catalog field.

	*src = *src2

	// TODO: if --verbose, show diff between config before and after.
	if err = ru.ConfigStore.Save(ctx, ru.Config); err != nil {
		return err
	}

	log.Debug("Edit source config: changes saved",
		lga.Src, src2.Handle, lga.Path, ru.ConfigStore.Location())
	return nil
}

// configEditBody skips the schema directive when checking for a config change.
func configEditBody(text []byte) []byte {
	if bytes.HasPrefix(text, []byte(config.SchemaDirectivePrefix)) {
		_, text, _ = bytes.Cut(text, []byte("\n"))
	}
	return text
}

// checkEditedSourceOptions returns an error if after, a source edited with
// sq config edit, has an option that doesn't apply to it (a base-only option,
// or another driver's) that the edit added, or whose value it changed. shown
// is the source as parsed from the text the editor opened with: an option
// with the same value there is unchanged, and allowed, so that an unrelated
// edit can be saved. Values are compared as parsed, so both sides come from
// the same YAML decoder. Keys not in reg aren't checked. The error names the
// source by handle, the handle the user edited. See #2150.
func checkEditedSourceOptions(reg *options.Registry, handle string, shown, after *source.Source) error {
	for _, k := range after.Options.Keys() {
		opt := reg.Get(k)
		if opt == nil || (opt.HasTag(options.TagSource) && !isOtherDriverOpt(after.Type(), opt)) {
			continue
		}

		if v, ok := shown.Options[k]; ok && reflect.DeepEqual(v, after.Options[k]) {
			continue
		}

		if !opt.HasTag(options.TagSource) {
			return errBaseOnlyOpt(opt)
		}
		return errOtherDriverOpt(opt, after.Type(), handle)
	}
	return nil
}

func getOptionsEditableText(reg *options.Registry, o options.Options, verbose bool) (string, error) {
	sb := strings.Builder{}
	if verbose {
		for i, opt := range reg.VisibleOpts(o) {
			if i > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString("# ")
			sb.WriteString(strings.ReplaceAll(opt.Help(), "\n", "\n# "))
			sb.WriteRune('\n')
			if !o.IsSet(opt) {
				sb.WriteString("#")
			}

			b, err := ioz.MarshalYAML(map[string]any{opt.Key(): opt.GetAny(o)})
			if err != nil {
				return "", err
			}

			sb.Write(b)
		}

		return sb.String(), nil
	}

	// Not verbose
	for _, opt := range reg.VisibleOpts(o) {
		// First we print the opts that have been set
		if !o.IsSet(opt) {
			continue
		}

		b, err := ioz.MarshalYAML(map[string]any{opt.Key(): opt.GetAny(o)})
		if err != nil {
			return "", err
		}

		sb.Write(b)
	}

	if len(o) > 0 && len(o) != len(reg.VisibleOpts(o)) {
		sb.WriteRune('\n')
	}

	// Now we print the unset opts
	for _, opt := range reg.VisibleOpts(o) {
		if o.IsSet(opt) {
			continue
		}

		sb.WriteString("#")
		b, err := ioz.MarshalYAML(map[string]any{opt.Key(): opt.GetAny(o)})
		if err != nil {
			return "", err
		}

		sb.Write(b)
	}

	return sb.String(), nil
}
