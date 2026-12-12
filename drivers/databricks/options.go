package databricks

import "github.com/neilotoole/sq/libsq/core/options"

// OptAnsiMode sets the ansi_mode session setting for a Databricks source. If
// set, at any level, it overrides the location's ansi_mode parameter.
var OptAnsiMode = options.NewBool(
	"driver.databricks.ansi-mode",
	nil,
	true,
	"Set the Databricks ansi_mode session setting",
	`Set the Databricks ansi_mode session setting. When true, the default, an
invalid cast or an arithmetic overflow is an error. When false, the warehouse
returns NULL for an invalid cast, such as CAST('abc' AS INT), and lets an
integer overflow wrap around. If this option is set, it overrides an
ansi_mode parameter in the source location.`,
	options.TagSource,
	"databricks",
)
