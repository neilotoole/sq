package diff

import "context"

// SetTableNamesFunc sets fn as the function that cfg uses to fetch a source's
// table names, in place of the run's metadata cache. Tests use it to make the
// fetch fail for one source.
func SetTableNamesFunc(cfg *Config, fn func(ctx context.Context, handle string) ([]string, error)) {
	cfg.tableNamesFn = fn
}
