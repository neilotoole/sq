package dbxfixture

import (
	"net/url"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// MySQLConfig returns a go-sql-driver config for loc, the mysql:// location
// of sq's MySQL Sakila held in envar, which the generator and the parity
// tests read as the reference. Only the location's user, password, host and
// database are used, so a query string is an error: silently ignoring one
// could drop a setting such as tls. The session time zone is UTC. Errors
// never contain the location.
func MySQLConfig(envar, loc string) (*mysql.Config, error) {
	u, err := url.Parse(loc)
	if err != nil || u.Scheme != "mysql" {
		return nil, errz.Errorf("envar {%s} must be a mysql:// location", envar)
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(loc, "#") {
		return nil, errz.Errorf("envar {%s} must have no query string or fragment", envar)
	}
	cfg := mysql.NewConfig()
	cfg.User = u.User.Username()
	cfg.Passwd, _ = u.User.Password()
	cfg.Net = "tcp"
	cfg.Addr = u.Host
	cfg.DBName = strings.TrimPrefix(u.Path, "/")
	cfg.Params = map[string]string{"time_zone": "'+00:00'"}
	return cfg, nil
}
