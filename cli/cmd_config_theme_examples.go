package cli

import "github.com/neilotoole/sq/cli/output"

func exampleThemeList() output.ThemeList {
	return output.ThemeList{
		Themes: []output.ThemeInfo{
			{
				Name: "default", Title: "Default", Coverage: "same",
				MinDepth: "16", FullDepth: "16", Builtin: true, Active: true,
			},
			exampleThemeInfo(),
			{
				Name: "typo", Path: "/home/alex/.config/sq/themes/typo.yml",
				Broken: "theme typo: line 1, column 9: invalid YAML",
			},
		},
		Terminal: output.ThemeTerminal{
			Mode: "dark", ModeSource: "default", Depth: "256", Skipped: "stdout isn't a terminal",
		},
	}
}

func exampleThemeShow() output.ThemeShow {
	paper := exampleThemeInfo()
	return output.ThemeShow{
		ThemeInfo: paper,
		Terminal:  output.ThemeTerminal{Mode: "dark", ModeSource: "flag", Depth: "truecolor"},
		Elements: []output.ThemeElement{
			{
				Key: "header", Fg: "#88c0d0", Bg: "236", Attrs: []string{"bold", "underline"},
				Origin: &output.ThemeElementOrigin{Theme: paper.Name, Key: "header", Path: paper.Path},
			},
			{
				Key: "string.uuid", Fg: "green",
				Origin: &output.ThemeElementOrigin{Theme: "default", Key: "string"},
			},
		},
	}
}

func exampleThemeInfo() output.ThemeInfo {
	return output.ThemeInfo{
		Name: "paper", Title: "Paper", Description: "Cool headers with a dark background.",
		Path: "/home/alex/.config/sq/themes/paper.yml", Coverage: "same",
		MinDepth: "256", FullDepth: "truecolor", Extends: []string{"default"},
	}
}
