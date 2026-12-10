package dbxfixture

import (
	"net/url"
	"slices"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// mysqlParams are the query parameters MySQLConfig keeps: connection and
// security settings, which do not change how values are returned.
var mysqlParams = []string{
	"allowCleartextPasswords", "allowNativePasswords", "allowPublicKeyRetrieval",
	"readTimeout", "serverPubKey", "timeout", "tls", "writeTimeout",
}

// MySQLConfig returns a go-sql-driver config for loc, the mysql:// location
// of sq's MySQL Sakila held in envar, which the generator and the parity
// tests read as the reference. It keeps the location's connection and
// security query parameters, such as tls, and rejects any other: one that
// changes how values are returned, such as tinyInt1IsBool, would break the
// comparisons. The session time zone is UTC. Errors never contain the
// location.
func MySQLConfig(envar, loc string) (*mysql.Config, error) {
	u, err := url.Parse(loc)
	if err != nil || u.Scheme != "mysql" {
		return nil, errz.Errorf("envar {%s} must be a mysql:// location", envar)
	}
	q := u.Query()
	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range q {
			if !yield(k) {
				return
			}
		}
	}) {
		if !slices.Contains(mysqlParams, k) {
			return nil, errz.Errorf("envar {%s} has unsupported query parameter {%s}", envar, k)
		}
	}
	// Encode, not RawQuery: ParseDSN splits on the last "/", which a raw
	// query may contain.
	cfg, err := mysql.ParseDSN("/?" + q.Encode())
	if err != nil {
		return nil, errz.Errorf("envar {%s} has an invalid query string", envar)
	}
	cfg.User = u.User.Username()
	cfg.Passwd, _ = u.User.Password()
	cfg.Net = "tcp"
	cfg.Addr = u.Host
	cfg.DBName = strings.TrimPrefix(u.Path, "/")
	if cfg.Params == nil {
		cfg.Params = map[string]string{}
	}
	cfg.Params["time_zone"] = "'+00:00'"
	return cfg, nil
}
