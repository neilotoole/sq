package cli

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/flag"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/colorz"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/termz"
)

// Cobra reports the target to the help callback. The invoking command
// (which owns --all and --theme) is available when execution returns.
type capturedHelp struct {
	target *cobra.Command
}

func captureHelp(root *cobra.Command) *capturedHelp {
	h := &capturedHelp{}
	root.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		h.target = cmd
	})
	return h
}

func (h *capturedHelp) render(cmd *cobra.Command, ru *run.Run) string {
	// Only the help command selects a view. In particular, --all on diff
	// or config keyring migrate has a different meaning.
	var topic string
	var full bool
	if cmd.Name() == "help" && !cmdFlagIsSetTrue(cmd, flag.Help) {
		_, topic = splitHelpTopic(cmd.Flags().Args())
		full = cmdFlagIsSetTrue(cmd, flag.HelpAll)
	}

	target := h.target
	if !target.HasParent() {
		return rootHelp(target, topic, full)
	}
	if ru.OptionsRegistry != nil && commandKey(target) == "config set" && target.Flags().NArg() == 1 {
		if opt := ru.OptionsRegistry.Get(target.Flags().Arg(0)); opt != nil {
			return helpConfigSet(opt)
		}
	}
	return subcommandHelp(target, topic, full)
}

func (h *capturedHelp) write(cmd *cobra.Command, ru *run.Run) error {
	if h.target == nil {
		return nil
	}
	text := h.render(cmd, ru)
	out := ru.Stdout
	if out == nil {
		out = cmd.OutOrStdout()
	}
	color := termz.IsColorTerminal(out)
	if ru.Config == nil {
		// Discovery (including "sq help --format text") skips config
		// and never queries the terminal for its background.
		color = color && !cmdFlagIsSetTrue(cmd, OptMonochrome.Flag().Name)
		var err error
		ru.Theme, err = discoveryTheme(cmd, out, color)
		if err != nil {
			return err
		}
	} else {
		if ru.Writers == nil {
			if err := resolveHelpTheme(cmd, ru); err != nil {
				return err
			}
		}
		// resolveTheme leaves the palette nil for monochrome output.
		// Use the theme directly, since a data format such as raw can
		// disable color on the normal output writer.
		color = color && ru.Theme != nil
	}

	if color {
		pr := output.NewPrinting()
		if ru.Theme != nil {
			pr.SetTheme(ru.Theme)
		}
		text = colorHelp(text, pr)
		out = colorableWriter(out)
	}
	_, err := strings.NewReader(text).WriteTo(out)
	return errz.Wrap(err, "write output")
}

// Cobra handles --help before preRun. Resolve only the color options,
// without opening --input or creating --output.
func resolveHelpTheme(cmd *cobra.Command, ru *run.Run) error {
	reg := &options.Registry{}
	reg.Add(OptMonochrome, OptTheme)
	flags, err := getOptionsFromFlags(cmd.Flags(), reg)
	if err != nil {
		return err
	}
	ru.Cmd = cmd
	return resolveTheme(cmd.Context(), ru, options.Merge(ru.Config.Options, flags), false)
}

// colorHelp styles the rendered text after column alignment. Leave the
// command definitions plain for completion, man pages and JSON help.
func colorHelp(text string, pr *output.Printing) string {
	var out strings.Builder
	out.Grow(len(text))
	var section string
	for chunk := range strings.SplitAfterSeq(text, "\n") {
		line, newline := strings.CutSuffix(chunk, "\n")
		switch line {
		case "Usage:", "Aliases:", "Examples:", "Available Commands:", "Additional Commands:",
			"Flags:", "Global Flags:", "Additional help topics:", "Commands:", "More help:",
			"Exit codes:":
			section = line
			line = pr.Header.Sprint(line)
		default:
			if strings.HasSuffix(line, " flags:") && !strings.HasPrefix(line, " ") {
				section = "Flags:"
				line = pr.Header.Sprint(line)
			} else {
				line = colorHelpLine(line, section, pr)
			}
		}
		out.WriteString(line)
		if newline {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func colorHelpLine(line, section string, pr *output.Printing) string {
	switch {
	case strings.HasPrefix(line, "  # "):
		return "  " + pr.Muted.Sprint(line[2:])
	case strings.HasPrefix(line, "  $ "):
		example := line[4:]
		if example == "sq" || strings.HasPrefix(example, "sq ") {
			example = pr.Name.Sprint("sq") + example[2:]
		}
		return "  " + pr.Muted.Sprint("$") + " " + example
	}
	switch section {
	case "Commands:":
		if row, ok := strings.CutPrefix(line, "  "); ok {
			label, names, _ := strings.Cut(row, " ")
			return "  " + label + " " + pr.Name.Sprint(names)
		}
	case "More help:":
		if row, ok := strings.CutPrefix(line, "  "); ok {
			name, desc, _ := strings.Cut(row, "  ")
			return "  " + pr.Name.Sprint(name) + "  " + desc
		}
	case "Usage:":
		if strings.HasPrefix(line, "  sq ") {
			return "  " + pr.Name.Sprint("sq") + line[4:]
		}
	case "Available Commands:", "Additional Commands:", "Additional help topics:", "Exit codes:":
		if row, ok := strings.CutPrefix(line, "  "); ok {
			name, _, _ := strings.Cut(row, " ")
			return "  " + pr.Name.Sprint(name) + row[len(name):]
		}
	case "Aliases:":
		if names, ok := strings.CutPrefix(line, "  "); ok {
			return "  " + pr.Name.Sprint(names)
		}
	case "Flags:", "Global Flags:":
		if m := helpFlagLine.FindStringSubmatch(line); m != nil {
			return m[1] + pr.Name.Sprint(m[2]) + m[3] + pr.Name.Sprint(m[4]) +
				pr.Muted.Sprint(m[5]) + m[6] + colorHelpDefault(m[7], pr)
		}
		// When the description wraps, the default is on a continuation
		// line, either alone or after the last of the text.
		if i := strings.Index(line, " (default "); i >= 0 && strings.HasSuffix(line, ")") {
			return line[:i] + colorHelpDefault(line[i:], pr)
		}
	}
	return line
}

// colorHelpDefault styles a hint such as ` (default "text")`. The value has
// its type's color, with the attributes of the surrounding hint, so that it
// is as subdued as the theme's hints are.
func colorHelpDefault(hint string, pr *output.Printing) string {
	const prefix, suffix = " (default ", ")"
	value, ok := strings.CutPrefix(hint, prefix)
	if !ok {
		return pr.Hint.Sprint(hint)
	}
	value = strings.TrimSuffix(value, suffix)

	var style *colorz.Style
	if strings.HasPrefix(value, `"`) {
		style = pr.String
	} else if _, err := strconv.ParseFloat(value, 64); err == nil {
		style = pr.Number
	} else if _, err = strconv.ParseBool(value); err == nil {
		style = pr.Bool
	} else if _, err = time.ParseDuration(value); err == nil {
		style = pr.Duration
	} else {
		return pr.Hint.Sprint(hint)
	}

	spec := style.Spec()
	spec.Attrs |= pr.Hint.Spec().Attrs
	return pr.Hint.Sprint(prefix) + colorz.NewStyle(spec).Sprint(value) + pr.Hint.Sprint(suffix)
}

// Match the shorthand, long name, value placeholder, description and default.
var helpFlagLine = regexp.MustCompile(
	`^( +)(?:(-\S)(, ))?(--[\w.-]+)( NAME VALUE| \S+)?(  +.*?)( \(default .*\))?$`,
)
