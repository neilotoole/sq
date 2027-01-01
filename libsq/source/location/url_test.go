package location_test

import (
	"net"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"

	clickhouse "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/go-sql-driver/mysql"
	"github.com/microsoft/go-mssqldb/msdsn"
	"github.com/sijms/go-ora/v2/configurations"
	"github.com/stretchr/testify/require"
	"github.com/xo/dburl"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/loccorpus"
)

// Each fuzz test here checks that sq accepts every URL that a driver's library does, and
// that both read it the same way. The only differences allowed are those that the functions
// at the end of the file return true for.

// addCorpus calls loccorpus.Setup, and adds the corpus's locations of type typ to f, as they
// are and with their placeholders resolved.
func addCorpus(f *testing.F, typ drivertype.Type) {
	f.Helper()
	reg := loccorpus.Setup(f)
	for _, c := range loccorpus.Cases() {
		if c.Type != typ {
			continue
		}
		f.Add(c.Location)
		if text, err := reg.Expand(f.Context(), c.Location); err == nil {
			f.Add(text)
		}
	}
}

// parseURL returns the parts and params of text, which the library accepts. It returns false
// if sq rejects text, and fails the test if that isn't an allowed difference.
func parseURL(t *testing.T, typ drivertype.Type, text string) (parts, params url.Values, ok bool) {
	t.Helper()
	parts, params, err := location.ParseURL(typ, text)
	if err == nil {
		return parts, params, true
	}

	hosts := []string{typedHosts(text)}
	if typ == drivertype.ClickHouse {
		hosts = strings.Split(hosts[0], ",")
	}
	problem, _, _ := strings.Cut(err.Error(), " at offset ")
	var allowed bool
	switch problem {
	case "invalid port":
		allowed = slices.ContainsFunc(hosts, hasLargePort) || slices.ContainsFunc(hosts, hasColonInHost)
		if addr, err := netip.ParseAddr(hosts[0]); err == nil && typ == drivertype.MSSQL {
			allowed = addr.Zone() != "" // go-mssqldb can connect to it if it has no zone.
		} else if err == nil && typ == drivertype.MySQL && addr.Is6() {
			allowed = addr.Zone() != "" || strings.HasSuffix(hosts[0], ":") // sq adds the port to that.
		}
	case "invalid host":
		allowed = typ == drivertype.ClickHouse && slices.ContainsFunc(hosts, hasTextBeforeBracket)
	case "NUL isn't allowed":
		allowed = hasNULInFragment(text)
	case "host has no port":
		allowed = typ == drivertype.Databricks && hasNoPort(hosts[0])
	case "fragment isn't allowed":
		allowed = (typ == drivertype.Cassandra || typ == drivertype.Databricks) && hasFragment(text)
	}
	require.True(t, allowed, "%s: %q", err, text)
	return nil, nil, false
}

func FuzzParseURL_SQLServer(f *testing.F) {
	addCorpus(f, drivertype.MSSQL)
	f.Add("sqlserver://alice:hun%40ter2@[::1]:1433/SQL%20EXPRESS?App+Name=sq&dial%20timeout=1&a;b=c&TLSMin")
	f.Add("sqlserver://alice:pw@2001:db8::1234?database=s")
	f.Add("sqlserver://fe80::1:1433/x")
	f.Fuzz(func(t *testing.T, text string) {
		if !strings.HasPrefix(text, "sqlserver://") {
			return // It isn't a URL.
		}
		cfg, err := msdsn.Parse(text)
		if err != nil {
			return
		}
		parts, params, ok := parseURL(t, drivertype.MSSQL, text)
		if !ok {
			return
		}

		// The rest is what splitConnectionStringURL does in go-mssqldb. A host with no port keeps
		// its brackets.
		want := map[string]string{}
		if parts.Has("user") {
			want["user id"] = parts.Get("user")
		}
		if parts.Has("password") {
			want["password"] = parts.Get("password")
		}
		hostPort := parts.Get("host") + parts.Get("port")
		host, port, err := net.SplitHostPort(hostPort)
		if err != nil {
			host = hostPort
		}
		want["server"] = host
		if parts.Has("database") {
			want["server"] += `\` + parts.Get("database")
		}
		if port != "" {
			want["port"] = port
		}
		for name, values := range params {
			want[strings.ToLower(name)] = values[0]
		}
		require.Equal(t, want, cfg.Parameters)
	})
}

func FuzzParseURL_MySQL(f *testing.F) {
	addCorpus(f, drivertype.MySQL)
	f.Add("mysql://alice:hun%40ter2@[::1]:3306/a%20b?tls=skip-verify&a;b&parseTime=true#f")
	f.Add("mysql://alice@./mysql.sock")
	f.Add("mysql://alice:pw@2001:db8::1/d")
	f.Add("mysql://alice:pw@h:3306/sales%3Fapp_token%3Dt0ken?x=1")
	f.Add("mysql://alice:pw@h:3306/x)%2Fsales")
	f.Fuzz(func(t *testing.T, text string) {
		if !strings.HasPrefix(text, "mysql://") {
			return // It's a DSN.
		}
		u, err := dburl.Parse(text)
		// The library panics if there's a param named "strict".
		if err != nil || strings.Contains(u.DSN, "strict") {
			return
		}
		cfg, err := mysql.ParseDSN(u.DSN)
		if err != nil {
			return
		}
		parts, params, ok := parseURL(t, drivertype.MySQL, text)
		if !ok {
			return
		}
		for name := range cfg.Params {
			if typed, err := url.QueryUnescape(name); err != nil || !params.Has(typed) {
				require.True(t, hasParamInPath(parts.Get("database")), "param %q", name)
				// It isn't one that sq can mask on its own.
				require.Equal(t, "mysql://xxxxx", location.ParseLiteral(drivertype.MySQL, text).Display())
			}
		}

		// The rest is what GenMysql does in dburl, and what ParseDSN does with the result.
		host, port, dbName := parts.Get("host"), parts.Get("port"), parts.Get("database")
		user, password := parts.Get("user"), parts.Get("password")
		if !hasAtInPath(dbName) && !hasColonInUser(user) && !hasPasswordOnly(user, password) {
			require.Equal(t, user, cfg.User)
			require.Equal(t, password, cfg.Passwd)
		}

		if host+port == "." || host+port == "" && dbName != "" { // It's a socket.
			if hasAtInPath(dbName) {
				return
			}
			if host == "" {
				dbName = "/" + dbName
			}
			require.Equal(t, path.Join(host, dbName), cfg.Addr)
			require.Empty(t, cfg.DBName) // There's no such socket, so all of it is the path.
			return
		}
		if hasSlashInDatabase(dbName) {
			return
		}
		host = trimBrackets(host)
		if host == "" {
			host = "localhost"
		}
		if port == "" || port == ":" {
			port = ":3306"
		}
		addr := host + port
		if ip, err := netip.ParseAddr(typedHosts(text)); err == nil && ip.Is6() {
			addr = net.JoinHostPort(host, "3306") // It has no brackets, so there's no port.
		}
		if _, _, err = net.SplitHostPort(addr); err != nil {
			addr = net.JoinHostPort(addr, "3306")
		}
		require.Equal(t, addr, cfg.Addr)

		dbName, _, _ = strings.Cut(dbName, "?")
		dbName, err = url.PathUnescape(dbName) // It's decoded twice.
		require.NoError(t, err)
		require.Equal(t, dbName, cfg.DBName)
	})
}

func FuzzParseURL_ClickHouse(f *testing.F) {
	addCorpus(f, drivertype.ClickHouse)
	f.Add("clickhouse://a:b@h1:1,[fe80::1%25en0]:2,h3/d?username=c&password=d&database=e&hosts=h4,h5:5&alt_hosts=+h6,")
	f.Add("//alice:hun%40ter2@h:9000/d?a;b&%zz&c#f")
	f.Fuzz(func(t *testing.T, text string) {
		opts, err := clickhouse.ParseDSN(text)
		if err != nil {
			return
		}
		parts, params, ok := parseURL(t, drivertype.ClickHouse, text)
		if !ok {
			return
		}

		// The rest is what fromDSN does in clickhouse-go.
		want := map[string]string{}
		for part, param := range map[string]string{"user": "username", "password": "password", "database": "database"} {
			want[part] = parts.Get(part)
			if params.Has(param) {
				want[part] = params.Get(param)
			}
		}
		require.Equal(t, want, map[string]string{
			"user": opts.Auth.Username, "password": opts.Auth.Password, "database": opts.Auth.Database,
		})

		var hosts []string
		for i, host := range parts["host"] {
			hosts = append(hosts, host+parts["port"][i])
		}
		// The library splits the hosts after it decodes them.
		addrs := strings.Split(strings.Join(hosts, ","), ",")
		addrs = append(splitHosts(params.Get("hosts")), addrs...)
		addrs = append(addrs, splitHosts(params.Get("alt_hosts"))...)
		require.Equal(t, addrs, opts.Addr)
	})
}

// splitHosts returns the hosts in a param of a ClickHouse URL.
func splitHosts(list string) []string {
	var hosts []string
	for host := range strings.SplitSeq(list, ",") {
		if host = strings.TrimSpace(host); host != "" {
			hosts = append(hosts, host)
		}
	}
	return hosts
}

func FuzzParseURL_Oracle(f *testing.F) {
	addCorpus(f, drivertype.Oracle)
	f.Add("oracle://alice:hun%40ter2@[::1]:1521/svc/?Service+Name=a&server=h2:1522&SID=b&a;b#f")
	f.Add("//alice:hunter2@:/?server=+,&server=h2:&service name=a")
	f.Fuzz(func(t *testing.T, text string) {
		u, err := url.Parse(text)
		// The library reads the file that "wallet" names, and "connstr" replaces the rest.
		if err != nil || len(paramValues(u.Query(), "WALLET")) > 0 || len(paramValues(u.Query(), "CONNSTR")) > 0 {
			return
		}
		cfg, err := configurations.ParseConfig(text)
		if err != nil {
			return
		}
		parts, params, ok := parseURL(t, drivertype.Oracle, text)
		if !ok {
			return
		}
		require.Equal(t, parts.Get("user"), cfg.UserID)
		require.Equal(t, parts.Get("password"), cfg.Password)

		// If a param is there with its name in different cases, which one the library uses varies.
		services := []string{strings.Trim(parts.Get("database"), "/")}
		if values := paramValues(params, "SERVICE NAME"); len(values) > 0 {
			services = nil
			for _, list := range values {
				services = append(services, list[0])
			}
		}
		require.Contains(t, services, cfg.ServiceName)

		host := trimBrackets(parts.Get("host"))
		servers := []configurations.ServerAddr{{Addr: host, Port: oraclePort(parts.Get("port"))}}
		if host == "" {
			servers = nil
			for _, list := range paramValues(params, "SERVER") {
				i := slices.IndexFunc(list, func(server string) bool { return strings.TrimSpace(server) != "" })
				if i < 0 {
					continue
				}
				addr, port, err := net.SplitHostPort(strings.TrimSpace(list[i]))
				require.NoError(t, err)
				servers = append(servers, configurations.ServerAddr{Addr: addr, Port: oraclePort(port)})
			}
		}
		require.Contains(t, servers, cfg.Servers[0])
	})
}

// FuzzParseURL_NetURL is for the drivers of sq that parse a URL with net/url themselves, and for
// the URL of a file.
func FuzzParseURL_NetURL(f *testing.F) {
	for _, typ := range []drivertype.Type{drivertype.Rqlite, drivertype.Cassandra, drivertype.Databricks} {
		addCorpus(f, typ)
		f.Add(string(typ) + "://alice:hun%40ter2@[fe80::1%25en0]:443/a%2Fb?c=d&e;f&%zz#")
		f.Add(string(typ) + "://alice@h?a#b")
	}
	f.Add("CASSANDRA://alice:hunter2@h:1/ks")
	addCorpus(f, drivertype.CSV)
	f.Add("HTTPS://alice:hun%40ter2@[fe80::1%25en0]:443/a%2Fb.csv?c=d&e;f&%zz&c2VjcmV0==#g")
	f.Fuzz(func(t *testing.T, text string) {
		scheme, _, _ := strings.Cut(text, "://")
		typ := drivertype.Type(scheme)
		if strings.EqualFold(scheme, string(drivertype.Cassandra)) {
			typ = drivertype.Cassandra // For the others, the scheme has to be in lower case.
		}
		pathPart := "database"
		if strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https") {
			typ, pathPart = drivertype.CSV, "path"
		}
		switch typ { //nolint:exhaustive
		case drivertype.Rqlite, drivertype.Databricks, drivertype.CSV:
		case drivertype.Cassandra:
			if strings.Contains(typedHosts(text), ",") {
				return // The driver splits it into hosts.
			}
		default:
			return
		}
		u, err := url.Parse(text)
		if err != nil || u.Hostname() == "" {
			return
		}
		parts, _, ok := parseURL(t, typ, text)
		if !ok {
			return
		}

		require.Equal(t, u.User != nil, parts.Has("user"))
		require.Equal(t, u.User.Username(), parts.Get("user"))
		password, hasPassword := u.User.Password()
		require.Equal(t, hasPassword, parts.Has("password"))
		require.Equal(t, password, parts.Get("password"))
		require.Equal(t, u.Host, parts.Get("host")+parts.Get("port"))
		urlPath := parts.Get(pathPart)
		if parts.Has(pathPart) {
			urlPath = "/" + urlPath
		}
		require.Equal(t, u.Path, urlPath)
	})
}

// paramValues returns the values of each param whose name is upper, as go-ora compares them.
func paramValues(params url.Values, upper string) [][]string {
	var lists [][]string
	for name, values := range params {
		if strings.ToUpper(name) == upper {
			lists = append(lists, values)
		}
	}
	return lists
}

// oraclePort returns the number that go-ora reads port as.
func oraclePort(port string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(port, ":"))
	if err != nil {
		return 1521
	}
	return n
}

// trimBrackets returns host without the brackets around an IPv6 address. Any other host can
// have a "]" in it, but doesn't start with a "[".
func trimBrackets(host string) string {
	if strings.HasPrefix(host, "[") {
		return host[1 : len(host)-1]
	}
	return host
}

// typedHosts returns the hosts and ports of a URL as they're typed.
func typedHosts(text string) string {
	_, rest, _ := strings.Cut(text, "//")
	authority := rest[:strings.IndexAny(rest+"/", "/?#")]
	return authority[strings.LastIndexByte(authority, '@')+1:]
}

// hasNoPort returns true if host has no ":" before a port. The Databricks driver rejects it too.
func hasNoPort(host string) bool {
	return !strings.Contains(host[strings.LastIndexByte(host, ']')+1:], ":")
}

// hasLargePort returns true if the port of a host is over 65535, so nothing can connect to
// it. The exception is that go-ora uses port 1521 if the number is too long for an integer.
func hasLargePort(host string) bool {
	port := host[strings.LastIndexByte(host, ':')+1:]
	_, err := strconv.ParseUint(port, 10, 16)
	return err != nil && port != "" && strings.Trim(port, "0123456789") == ""
}

// hasColonInHost returns true if there's a ":" in a host that has no brackets. The libraries
// take what's after the last one for the port, and then can't connect to the rest, unless all of it
// is an IPv6 address, for SQL Server and MySQL. It can be part of the password, as in
// "alice:hunter2:3306/d".
func hasColonInHost(host string) bool {
	return !strings.HasPrefix(host, "[") && strings.Count(host, ":") > 1
}

// hasTextBeforeBracket returns true if an IPv6 address has text before it. ClickHouse's
// library ignores that text, but it can be the password, as in "alice:hunter2[::1]:9000".
func hasTextBeforeBracket(host string) bool {
	return strings.LastIndexByte(host, '[') > 0
}

// hasNULInFragment returns true if there's a NUL after the "#", where net/url allows one. To
// sq, that's part of a placeholder.
func hasNULInFragment(text string) bool {
	_, fragment, _ := strings.Cut(text, "#")
	return strings.Contains(fragment, "\x00")
}

// hasFragment returns true if there's text after the "#". The Cassandra and Databricks drivers
// reject it too.
func hasFragment(text string) bool {
	_, fragment, _ := strings.Cut(text, "#")
	return fragment != ""
}

// hasAtInPath returns true if there's an "@" in the path of a MySQL URL. dburl doesn't escape
// the path in the DSN, so go-sql-driver can take the "@" for the end of the login.
func hasAtInPath(dbName string) bool {
	return strings.Contains(dbName, "@")
}

// hasParamInPath returns true if there's a "?" in the path of a MySQL URL, typed as "%3F". dburl
// doesn't escape it in the DSN, so go-sql-driver takes what's after it for params.
func hasParamInPath(dbName string) bool {
	return strings.Contains(dbName, "?")
}

// hasSlashInDatabase returns true if there's a "/" in the database of a MySQL URL. dburl doesn't
// escape it in the DSN, so go-sql-driver takes what's before it for part of the address.
func hasSlashInDatabase(dbName string) bool {
	return strings.Contains(dbName, "/")
}

// hasColonInUser returns true if there's a ":" in the user of a MySQL URL, typed as "%3A".
// dburl doesn't escape it in the DSN, so there the password starts after it.
func hasColonInUser(user string) bool {
	return strings.Contains(user, ":")
}

// hasPasswordOnly returns true if a MySQL URL has a password but no user. dburl drops the
// password.
func hasPasswordOnly(user, password string) bool {
	return user == "" && password != ""
}
