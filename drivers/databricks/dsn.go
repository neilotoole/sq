package databricks

import (
	"net/url"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/source/location"
)

const locPrefix = "databricks://"

// dsnFromLocation returns the databricks-sql-go DSN for the sq location loc:
// loc without its "databricks://" prefix. Unless loc sets param
// enableTelemetry, the DSN sets it to false. The returned error never
// includes the location's credentials.
func dsnFromLocation(loc string) (string, error) {
	if !strings.HasPrefix(loc, locPrefix) {
		return "", errz.Errorf("databricks: location doesn't start with %q: %s", locPrefix, location.Redact(loc))
	}

	u, err := url.ParseRequestURI(loc)
	if err != nil {
		return "", errz.Errorf("databricks: invalid location: %s", location.Redact(loc))
	}

	q := u.Query()
	if !q.Has("enableTelemetry") {
		q.Set("enableTelemetry", "false")
		u.RawQuery = q.Encode()
	}

	return strings.TrimPrefix(u.String(), locPrefix), nil
}
