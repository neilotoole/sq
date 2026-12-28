package config_test

import "golang.org/x/sys/windows"

// errReadOnlyFS is the error from a write to a read-only volume.
const errReadOnlyFS = windows.ERROR_WRITE_PROTECT
