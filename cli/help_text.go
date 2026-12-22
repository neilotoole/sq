package cli

import (
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/core/termz"
)

// captureHelp lets Cobra and pflag finish aligning the text before we add
// color. The caller writes it after execution so theme and write errors can
// be returned even though Cobra's help callback has no error result.
func captureHelp(root *cobra.Command, ru *run.Run) *strings.Builder {
	var text strings.Builder
	plain := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		// Use the parsed argument so a trailing --theme value can't
		// be mistaken for the option name.
		if ru.OptionsRegistry != nil && cmd.Flags().NArg() == 1 && commandKey(cmd) == "config set" {
			if opt := ru.OptionsRegistry.Get(cmd.Flags().Arg(0)); opt != nil {
				text.WriteString(helpConfigSet(opt))
				return
			}
		}

		out := cmd.OutOrStdout()
		cmd.SetOut(&text)
		defer cmd.SetOut(out)
		plain(cmd, args)
	})
	return &text
}

func writeTextHelp(cmd *cobra.Command, ru *run.Run, text string) error {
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

// colorHelp styles only the recognizable parts of Cobra's text. Leave the
// command definitions plain for completion, man pages and JSON help.
func colorHelp(text string, pr *output.Printing) string {
	var out strings.Builder
	out.Grow(len(text))
	var section string
	for chunk := range strings.SplitAfterSeq(text, "\n") {
		line, newline := strings.CutSuffix(chunk, "\n")
		switch line {
		case "Usage:", "Aliases:", "Examples:", "Available Commands:", "Additional Commands:",
			"Flags:", "Global Flags:", "Additional help topics:":
			section = line
			line = pr.Header.Sprint(line)
		default:
			line = colorHelpLine(line, section, pr)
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
	case "Usage:":
		if strings.HasPrefix(line, "  sq ") {
			return "  " + pr.Name.Sprint("sq") + line[4:]
		}
	case "Available Commands:", "Additional Commands:", "Additional help topics:":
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
				pr.Muted.Sprint(m[5]) + m[6] + pr.Hint.Sprint(m[7])
		}
	}
	return line
}

// pflag prints an optional shorthand, the long name, a type or boolean
// annotation, padding and description, and an optional default.
var helpFlagLine = regexp.MustCompile(`^( +)(?:(-\S)(, ))?(--[\w.-]+)(\[=[^\]]+\]| \S+)?(  +.*?)( \(default .*\))?$`)
