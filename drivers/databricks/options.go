package databricks

import "github.com/neilotoole/sq/libsq/core/options"

// OptAnsiMode sets the ansi_mode session setting for a Databricks source. If
// set, at any level, it overrides the location's ansi_mode parameter.
var OptAnsiMode = options.NewBool(
	"driver.databricks.ansi-mode",
	nil,
	true,
	"Set the Databricks ansi_mode session setting",
	`Set the Databricks ansi_mode session setting. When true, the default, a
value that can't be cast to its type, such as a value too large for its
column, is an error. When false, the value becomes NULL, so --insert can
write NULL in place of a value that doesn't fit. If this option is set, it
overrides an ansi_mode parameter in the source location.`,
	options.TagSource,
	"databricks",
)
