package location

import (
	"strings"

	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// ParamClass says whether the value of a connection param can be shown.
type ParamClass uint8

const (
	ParamUnlisted ParamClass = iota // not known, so it's masked
	ParamSafe
	ParamSecret
)

// ClassifyParam returns the class of a param of driver typ. Case doesn't matter. It
// returns ParamUnlisted if typ has no grammar.
func ClassifyParam(typ drivertype.Type, key string) ParamClass {
	return paramClasses[typ][strings.ToLower(key)]
}

// paramClasses has the class of each known param, by its name in lower case, for each
// driver that has a grammar.
var paramClasses = map[drivertype.Type]map[string]ParamClass{ //nolint:exhaustive
	// Param "options" isn't here, because it can set anything.
	drivertype.Pg: {
		"password":    ParamSecret,
		"sslpassword": ParamSecret,

		"user":                                ParamSafe,
		"host":                                ParamSafe,
		"hostaddr":                            ParamSafe,
		"port":                                ParamSafe,
		"dbname":                              ParamSafe,
		"database":                            ParamSafe,
		"application_name":                    ParamSafe,
		"fallback_application_name":           ParamSafe,
		"channel_binding":                     ParamSafe,
		"client_encoding":                     ParamSafe,
		"connect_timeout":                     ParamSafe,
		"datestyle":                           ParamSafe,
		"default_query_exec_mode":             ParamSafe,
		"description_cache_capacity":          ParamSafe,
		"gssencmode":                          ParamSafe,
		"idle_in_transaction_session_timeout": ParamSafe,
		"krbspn":                              ParamSafe,
		"krbsrvname":                          ParamSafe,
		"lock_timeout":                        ParamSafe,
		"max_protocol_version":                ParamSafe,
		"min_protocol_version":                ParamSafe,
		"passfile":                            ParamSafe,
		"pool_health_check_period":            ParamSafe,
		"pool_max_conn_idle_time":             ParamSafe,
		"pool_max_conn_lifetime":              ParamSafe,
		"pool_max_conn_lifetime_jitter":       ParamSafe,
		"pool_max_conns":                      ParamSafe,
		"pool_min_conns":                      ParamSafe,
		"pool_min_idle_conns":                 ParamSafe,
		"pool_ping_timeout":                   ParamSafe,
		"require_auth":                        ParamSafe,
		"search_path":                         ParamSafe,
		"service":                             ParamSafe,
		"servicefile":                         ParamSafe,
		"ssl":                                 ParamSafe,
		"sslcert":                             ParamSafe,
		"sslcertmode":                         ParamSafe,
		"sslkey":                              ParamSafe,
		"sslmode":                             ParamSafe,
		"sslnegotiation":                      ParamSafe,
		"sslrootcert":                         ParamSafe,
		"sslsni":                              ParamSafe,
		"statement_cache_capacity":            ParamSafe,
		"statement_timeout":                   ParamSafe,
		"target_session_attrs":                ParamSafe,
		"timezone":                            ParamSafe,
	},
	drivertype.MSSQL: {
		"password": ParamSecret,
		"app name": ParamSafe,
		"user id":  ParamSafe,
	},
	drivertype.MySQL: {
		"tls": ParamSafe,
	},
	drivertype.ClickHouse: {
		"alt_hosts": ParamSafe,
		"username":  ParamSafe,
	},
}

// loginParams has what a param sets, for one that sets the user, password, host or
// database by another name. The names are in lower case.
var loginParams = map[drivertype.Type]map[string]string{ //nolint:exhaustive
	drivertype.Pg:         {"dbname": "database"},
	drivertype.MSSQL:      {"password": "password", "user id": "user"},
	drivertype.ClickHouse: {"alt_hosts": "host", "username": "user"},
}
