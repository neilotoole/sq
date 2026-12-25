package cli

import (
	"github.com/spf13/cobra"

	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/theme"
	"github.com/neilotoole/sq/cli/schemagen"
	"github.com/neilotoole/sq/libsq/core/colorz"
)

func configThemeListContracts() []schemagen.Contract {
	info := schemagen.ModelOf[output.ThemeInfo]("ThemeInfo", "A listed theme or an unusable theme file.").
		WithConstraints(themeInfoConstraints()...)
	return []schemagen.Contract{{
		Title:       "sq config theme ls --json",
		Description: "Built-in and user color themes, with the active theme and problems marked inline.",
		Root:        schemagen.RootOf[output.ThemeList](info, themeTerminalModel()).WithExamples(exampleThemeList()),
	}}
}

func configThemeShowContracts() []schemagen.Contract {
	keys := theme.AllKeys()
	values := make([]string, len(keys))
	for i, k := range keys {
		values[i] = k.String()
	}
	key := schemagen.ModelOf[output.ThemeElementKey]("ElementKey", "A key from sq's theme element registry.").
		WithConstraints(schemagen.StringEnum("", values...))
	origin := schemagen.ModelOf[output.ThemeElementOrigin]("ThemeElementOrigin",
		"The theme and key that supplied an element's style.", key)
	// Color.String emits decimal indexes 16 through 255 and lowercase RGB hex.
	const colorPattern = `^(1[6-9]|[2-9][0-9]|1[0-9]{2}|2[0-4][0-9]|25[0-5]|#[0-9a-f]{6})$`
	element := schemagen.ModelOf[output.ThemeElement]("ThemeElement", "A resolved theme element.", key, origin).
		WithConstraints(
			schemagen.StringEnumOrPattern("fg", colorPattern, colorz.ColorNames()...),
			schemagen.StringEnumOrPattern("bg", colorPattern, colorz.ColorNames()...),
			schemagen.UniqueStringItems("attrs", colorz.AttrNames()...),
		)
	rules := append(themeInfoConstraints(),
		schemagen.Required("coverage"),
		schemagen.Required("min_color_depth"),
		schemagen.Required("full_color_depth"),
		schemagen.Omitted("broken"),
		schemagen.Omitted("skipped"),
	)
	return []schemagen.Contract{{
		Title:       "sq config theme show --json",
		Description: "A color theme's details and resolved element styles.",
		Root: schemagen.RootOf[output.ThemeShow](themeTerminalModel(), element).
			WithConstraints(rules...).WithExamples(exampleThemeShow()),
	}}
}

func themeInfoConstraints() []schemagen.Constraint {
	return []schemagen.Constraint{
		schemagen.StringEnum("coverage", theme.CoverageSame, theme.CoverageSeparate,
			theme.CoverageDarkOnly, theme.CoverageLightOnly),
		schemagen.StringEnum("min_color_depth", colorz.Depth16.String(), colorz.Depth256.String()),
		schemagen.StringEnum("full_color_depth",
			colorz.Depth16.String(), colorz.Depth256.String(), colorz.DepthTrue.String()),
	}
}

func themeTerminalModel() schemagen.Model {
	return schemagen.ModelOf[output.ThemeTerminal]("ThemeTerminal", "The background and color depth used for themes.").
		WithConstraints(
			schemagen.StringEnum("mode", themeModeDark, themeModeLight),
			schemagen.StringEnum("mode_source", "option", "flag", "pinned", "osc11", "colorfgbg", "default"),
			schemagen.StringEnum("color_depth", colorz.Depth16.String(), colorz.Depth256.String(), colorz.DepthTrue.String()),
		)
}

func configThemeShowSchemaMode(cmd *cobra.Command, args []string) (string, error) {
	if len(args) > 0 {
		if err := themeNameError(args[0]); err != nil {
			return "", err
		}
	}
	_, err := configThemeShowBackground(cmd)
	return "", err
}
