package cli

import (
	"time"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/output"
	"github.com/neilotoole/sq/cli/output/commonw"
	"github.com/neilotoole/sq/cli/output/format"
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/schemagen"
	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/driver"
)

func exampleConfigLocation() jsonw.ConfigInfo {
	return jsonw.ConfigInfo{Location: "/home/alex/.config/sq", Origin: config.OriginDefault}
}

func exampleConfigValues() options.Options {
	return options.Options{
		OptFormat.Key():                 format.JSON,
		driver.OptConnMaxOpen.Key():     0,
		driver.OptConnMaxIdleTime.Key(): 30 * time.Second,
	}
}

func exampleLocalConfigOption() commonw.VerboseOpt {
	local := options.Options{driver.OptConnMaxOpen.Key(): 0}
	return commonw.NewVerboseOpt(driver.OptConnMaxOpen, output.ConfigOptions{Values: local, Source: local})
}

func exampleInheritedConfigOption() commonw.VerboseOpt {
	return commonw.NewVerboseOpt(driver.OptConnMaxOpen, output.ConfigOptions{
		Values: options.Options{driver.OptConnMaxOpen.Key(): 5},
		Source: options.Options{},
	})
}

func configGetExamples() schemagen.Examples {
	return configExamples(
		options.Options{driver.OptConnMaxOpen.Key(): 0},
		options.Options{driver.OptConnMaxOpen.Key(): nil},
		exampleInheritedConfigOption(),
	)
}

func configListExamples() schemagen.Examples {
	verbose := exampleLocalConfigOption()
	return configExamples(exampleConfigValues(), options.Options{}, map[string]commonw.VerboseOpt{verbose.Key: verbose})
}

func configExamples(values ...any) schemagen.Examples {
	defaults := commonw.NewVerboseOpt(driver.OptConnMaxOpen, output.ConfigOptions{Source: options.Options{}})
	return schemagen.Examples{
		Values: values,
		Definitions: map[string]schemagen.Examples{
			"VerboseOption": {
				Values: []any{exampleLocalConfigOption(), exampleInheritedConfigOption(), defaults},
				Properties: schemagen.PropertyExamples{
					"key":    {driver.OptConnMaxOpen.Key()},
					"source": {"source", "base", "default"},
				},
			},
		},
	}
}
