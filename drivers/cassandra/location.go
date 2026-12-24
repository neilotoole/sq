package cassandra

import (
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// The query params of a location.
const (
	paramConsistency   = "consistency"
	paramPageSize      = "page_size"
	paramTimeout       = "timeout"
	paramTLS           = "tls"
	paramTLSCA         = "tls_ca"
	paramTLSCert       = "tls_cert"
	paramTLSKey        = "tls_key"
	paramTLSSkipVerify = "tls_skip_verify"
)

const (
	defaultPort = 9042

	// defaultConsistency reads what the same client wrote, and needs only the
	// nodes of one data center.
	defaultConsistency = gocql.LocalQuorum

	// defaultTimeout is how long to wait for the response to a statement, or for
	// a page of rows. The server gives up on a read or a write sooner than that,
	// but not on counting the rows of a large table.
	defaultTimeout = time.Minute
)

// connParams returns the location's params, with their possible values, for
// shell completion.
func connParams() map[string][]string {
	return map[string][]string{
		paramConsistency: {
			"LOCAL_QUORUM", "LOCAL_ONE", "ONE", "TWO", "THREE", "QUORUM", "EACH_QUORUM", "ALL",
		},
		paramPageSize:      {"5000"},
		paramTimeout:       {"1m"},
		paramTLS:           {"true", "false"},
		paramTLSCA:         nil,
		paramTLSCert:       nil,
		paramTLSKey:        nil,
		paramTLSSkipVerify: {"true", "false"},
	}
}

// clusterConfig returns the gocql config for loc, a location such as:
//
//	cassandra://user:pass@host1,host2:9042/keyspace?consistency=ONE
//
// If schma is non-empty, it's used in place of the location's keyspace. An
// error never includes any of the password.
func clusterConfig(loc, schma string) (*gocql.ClusterConfig, error) {
	errMalformed := errz.New("cassandra: invalid location: malformed URL")
	u, err := url.Parse(loc)
	if err != nil {
		// The error can quote a part of the password as if it were a port.
		return nil, errMalformed
	}
	if strings.Contains(loc, "#") {
		// A location has no fragment, so it's probably in the password, whose
		// start would be the host.
		return nil, errMalformed
	}
	cfg, err := urlConfig(u, schma)
	if err != nil && strings.Contains(u.Path+u.RawQuery, "@") {
		// If the password has an unescaped "/" or "?", the rest of it is in one of
		// these, and the error can quote it.
		return nil, errMalformed
	}
	return cfg, err
}

// keyspaceRx matches the name of a keyspace, or no name. Only ScyllaDB has names
// with "-" or ".", for the tables of its DynamoDB API.
var keyspaceRx = regexp.MustCompile(`^[\w.-]*$`)

// urlConfig implements clusterConfig for u, a parsed location.
func urlConfig(u *url.URL, schma string) (*gocql.ClusterConfig, error) {
	if u.Scheme != string(Type) {
		return nil, errz.Errorf("cassandra: invalid location: scheme must be {%s}", Type)
	}

	hosts, err := parseHosts(u.Host)
	if err != nil {
		return nil, err
	}
	cfg := gocql.NewCluster(hosts...)
	cfg.Consistency = defaultConsistency
	cfg.Timeout = defaultTimeout

	cfg.Keyspace = strings.Trim(u.Path, "/")
	if !keyspaceRx.MatchString(cfg.Keyspace) {
		return nil, errz.Errorf("cassandra: invalid location: invalid keyspace {%s}", cfg.Keyspace)
	}
	if schma != "" {
		cfg.Keyspace = schma
	}

	if u.User != nil {
		pass, _ := u.User.Password()
		cfg.Authenticator = gocql.PasswordAuthenticator{Username: u.User.Username(), Password: pass}
	}
	return cfg, applyParams(cfg, u.RawQuery)
}

// parseHosts returns the "host:port" of each of the comma-separated hosts of a
// location. A host without a port has the port of the next host that has one,
// or else the default port.
func parseHosts(s string) ([]string, error) {
	hosts := strings.Split(s, ",")
	port := strconv.Itoa(defaultPort)
	for i, hostport := range slices.Backward(hosts) {
		u := url.URL{Host: hostport}
		if u.Hostname() == "" {
			return nil, errz.New("cassandra: invalid location: missing host")
		}
		if u.Port() != "" {
			port = u.Port()
		}
		// If a port isn't a number, url.URL takes it for a part of the host.
		_, err := strconv.ParseUint(port, 10, 16)
		if err != nil || (strings.Contains(u.Hostname(), ":") && !strings.HasPrefix(hostport, "[")) {
			return nil, errz.New("cassandra: invalid location: invalid port")
		}
		hosts[i] = net.JoinHostPort(u.Hostname(), port)
	}
	return hosts, nil
}

// applyParams sets the fields of cfg from the location's query.
func applyParams(cfg *gocql.ClusterConfig, rawQuery string) error {
	params, err := url.ParseQuery(rawQuery)
	if err != nil {
		return errz.New("cassandra: invalid location: invalid query params")
	}

	// tlsParam is a TLS param that the location has, other than tls itself.
	var useTLS bool
	var tlsParam string
	tlsOpts := &gocql.SslOptions{EnableHostVerification: true}

	for name, vals := range params {
		val := vals[len(vals)-1]
		switch name {
		case paramConsistency:
			// The others are for conditional writes, or only for writes.
			if !slices.Contains(connParams()[name], strings.ToUpper(val)) {
				return errz.Errorf("cassandra: invalid location: param {%s}: unknown consistency {%s}", name, val)
			}
			cfg.Consistency, err = gocql.ParseConsistencyWrapper(val)
		case paramPageSize:
			if cfg.PageSize, err = strconv.Atoi(val); err == nil && cfg.PageSize < 1 {
				err = errz.New("must be at least 1")
			}
		case paramTimeout:
			if cfg.Timeout, err = time.ParseDuration(val); err == nil && cfg.Timeout < 0 {
				err = errz.New("must not be negative")
			}
		case paramTLS:
			useTLS, err = strconv.ParseBool(val)
		case paramTLSSkipVerify:
			var skip bool
			skip, err = strconv.ParseBool(val)
			tlsOpts.EnableHostVerification, tlsParam = !skip, name
		case paramTLSCA:
			tlsOpts.CaPath, tlsParam = val, name
		case paramTLSCert:
			tlsOpts.CertPath, tlsParam = val, name
		case paramTLSKey:
			tlsOpts.KeyPath, tlsParam = val, name
		default:
			return errz.Errorf("cassandra: invalid location: unknown param {%s}", name)
		}
		if err != nil {
			return errz.Wrapf(err, "cassandra: invalid location: param {%s}", name)
		}
	}

	switch {
	case useTLS:
		cfg.SslOpts = tlsOpts
	case tlsParam != "":
		// The user expects an encrypted connection.
		return errz.Errorf("cassandra: invalid location: param {%s} requires {tls=true}", tlsParam)
	}
	if (tlsOpts.CertPath == "") != (tlsOpts.KeyPath == "") {
		return errz.Errorf("cassandra: invalid location: params {%s} and {%s} require each other",
			paramTLSCert, paramTLSKey)
	}
	return nil
}
