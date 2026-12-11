package location

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/secret"
)

const (
	// dbxPrefix is the scheme prefix of sq's canonical Databricks location.
	dbxPrefix = "databricks://"

	// dbxDefaultPort is the port the classifier adds when the input has none.
	dbxDefaultPort = "443"

	// dbxPATUser is the userinfo user of a personal access token (PAT): the
	// PAT is its password.
	dbxPATUser = "token"

	// dbxOSuffix is the percent-encoded "?o=" that carries the workspace ID
	// routing key in the HTTP path of a canonical location.
	dbxOSuffix = "%3Fo%3D"
)

var (
	// dbxHTTPPathRe matches a Databricks HTTP path: a SQL warehouse's
	// (/sql/1.0/warehouses/<id>, or the older /sql/1.0/endpoints/<id>), or a
	// cluster's (/sql/protocolv1/o/<workspace-id>/<cluster-id>). The last
	// segment may carry an encoded ?o= suffix.
	dbxHTTPPathRe = regexp.MustCompile(
		`^/sql/(?:1\.0/(?:warehouses|endpoints)|protocolv1/o/[A-Za-z0-9._~-]+)/[A-Za-z0-9._~%-]+$`,
	)

	// dbxWorkspaceIDRe matches a workspace ID, the value of the ?o= routing
	// key.
	dbxWorkspaceIDRe = regexp.MustCompile(`^[0-9]+$`)

	// dbxDecodedOSuffixRe matches the "?o=<workspace-id>" routing suffix at
	// the end of a decoded path segment. The key is only a lowercase "o",
	// the only form the driver reads as the workspace ID.
	dbxDecodedOSuffixRe = regexp.MustCompile(`\?o=[0-9]+$`)
)

// errDBXOnlyPAT is the message of the error for a JDBC URL with an AuthMech
// other than 3 (PAT).
const errDBXOnlyPAT = "databricks: JDBC AuthMech isn't supported: " +
	"only personal access token (PAT) authentication is supported"

// ClassifyDatabricks reports whether input is a Databricks location in one of
// the forms users copy from Databricks, and if so returns it in sq's
// canonical form ("form A"):
//
//	databricks://[token[:<PAT>]@]<host>:<port>/<http-path>[?<params>]
//
// The recognized forms are:
//
//   - the canonical form, with or without a port;
//   - a scheme-less databricks-sql-go DSN, or the same with an "https://"
//     prefix, if it has "token:" or "token@" userinfo, or a host-like
//     authority plus a Databricks HTTP path (/sql/1.0/warehouses/<id>, or
//     /sql/protocolv1/o/<workspace-id>/<cluster-id>);
//   - a JDBC URL, "jdbc:databricks://" or "jdbc:spark://", with AuthMech=3
//     (PAT) or no AuthMech. The /<schema> segment or ConnSchema becomes the
//     schema param, and ConnCatalog the catalog param. UID=token with PWD
//     gives the PAT; with no PWD, or with neither, the location has no
//     credentials.
//
// A missing port becomes 443. A "?o=<workspace-id>" routing key, as a query
// parameter or inside a JDBC httpPath, moves into the HTTP path, encoded as
// "%3Fo%3D<workspace-id>".
//
// ${scheme:path} placeholders are kept intact, wherever they are. A
// location that is a single placeholder is never classified: ok is false
// and err is nil, even if strict.
//
// The results are:
//
//   - ok is true: input is a valid Databricks location, and loc is its
//     canonical form;
//   - ok is false and err is nil: input isn't a Databricks location;
//   - err is non-nil: input is recognized as a Databricks location, but is
//     invalid; or strict is true and input isn't a Databricks location.
//
// The error never includes any part of input.
func ClassifyDatabricks(input string, strict bool) (loc string, ok bool, err error) {
	refs, refsErr := secret.ExtractRefs(input)
	if refsErr == nil && len(refs) == 1 {
		if rest, rerr := secret.ReplaceRefs(input, func(int, secret.Ref) string { return "" }); rerr == nil &&
			strings.TrimSpace(rest) == "" {
			return "", false, nil
		}
	}

	// Swap each placeholder for a digit-only sentinel, which is valid in
	// every URL position, and swap them back afterwards. If that fails,
	// which is astronomically unlikely, the placeholders stay as they are,
	// and an input with one is likely to be invalid.
	s, sentinels, placeholders := input, []string(nil), []string(nil)
	if refsErr == nil && len(refs) > 0 {
		if picked, pickOK := pickSentinels(input, len(refs)); pickOK {
			swapped, swapErr := secret.ReplaceRefs(input, func(i int, _ secret.Ref) string {
				return picked[i]
			})
			if swapErr == nil {
				s, sentinels = swapped, picked
				placeholders = make([]string, len(refs))
				for i, ref := range refs {
					placeholders[i] = "${" + ref.Scheme + ":" + ref.Path + "}"
				}
			}
		}
	}

	c := dbxClassifier{sentinels: sentinels}
	loc, ok, err = c.classify(s)
	switch {
	case err != nil:
		return "", false, err
	case !ok && strict:
		return "", false, errz.New("databricks: location isn't a Databricks location")
	case !ok:
		return "", false, nil
	}

	for i := range sentinels {
		loc = strings.Replace(loc, sentinels[i], placeholders[i], 1)
	}
	return loc, true, nil
}

// DatabricksWithTokenUser returns the canonical Databricks location loc with
// userinfo user "token" if loc has no userinfo, so that sq add -p can fill in
// the PAT as the password. Any other loc is returned unchanged.
func DatabricksWithTokenUser(loc string) string {
	rest, ok := strings.CutPrefix(loc, dbxPrefix)
	if !ok {
		return loc
	}
	authority := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority = rest[:i]
	}
	if strings.Contains(authority, "@") {
		return loc
	}
	return dbxPrefix + dbxPATUser + "@" + rest
}

// dbxClassifier implements ClassifyDatabricks on input whose placeholders
// have been swapped for sentinels.
type dbxClassifier struct {
	// sentinels are the placeholder sentinels in the input, or nil.
	sentinels []string
}

// classify implements ClassifyDatabricks, without the placeholder handling.
func (c dbxClassifier) classify(s string) (loc string, ok bool, err error) {
	switch {
	case strings.HasPrefix(s, dbxPrefix):
		return c.classifyURL(s[len(dbxPrefix):], true)
	case hasPrefixFold(s, "jdbc:databricks://"):
		return c.classifyJDBC(s[len("jdbc:databricks://"):])
	case hasPrefixFold(s, "jdbc:spark://"):
		return c.classifyJDBC(s[len("jdbc:spark://"):])
	case hasPrefixFold(s, "https://"):
		return c.classifyURL(s[len("https://"):], false)
	case strings.Contains(s, "://"):
		return "", false, nil
	default:
		return c.classifyURL(s, false)
	}
}

// classifyURL classifies rest, the part of a URL-shaped input after its
// scheme (if any). If canonical is true, the input had the databricks://
// prefix, so it is a Databricks location whatever its shape; otherwise it is
// one only if it has "token" userinfo, or a host-like authority plus a
// Databricks HTTP path.
func (c dbxClassifier) classifyURL(rest string, canonical bool) (loc string, ok bool, err error) {
	if !canonical && !isDBXCandidate(rest) {
		return "", false, nil
	}

	u, err := url.Parse(dbxPrefix + rest)
	if err != nil || u.Opaque != "" || u.Fragment != "" || strings.Contains(rest, "#") {
		// url.Error embeds the input, so it isn't wrapped.
		return "", false, errz.New("databricks: invalid location")
	}
	if u.Hostname() == "" {
		return "", false, errz.New("databricks: location has no host")
	}
	if u.User != nil && u.User.Username() != dbxPATUser {
		return "", false, errz.Errorf("databricks: userinfo user must be %q", dbxPATUser)
	}

	path := u.EscapedPath()
	if !canonical && !dbxHTTPPathRe.MatchString(path) {
		return "", false, errz.New("databricks: location path isn't a Databricks HTTP path")
	}

	query, wsid, err := extractDBXWorkspaceID(u.RawQuery)
	if err != nil {
		return "", false, err
	}
	if path, err = withDBXWorkspaceID(path, wsid); err != nil {
		return "", false, err
	}

	var userinfo string
	if u.User != nil {
		userinfo = u.User.String() + "@"
	}
	return c.build(userinfo, u.Host, u.Port(), path, query), true, nil
}

// classifyJDBC classifies rest, the part of a Databricks JDBC URL after
// "jdbc:databricks://" or "jdbc:spark://". The input is always a Databricks
// location: it is either valid, or an error.
func (c dbxClassifier) classifyJDBC(rest string) (loc string, ok bool, err error) {
	head, propsText, _ := strings.Cut(rest, ";")

	props := make(map[string]string)
	for _, prop := range strings.Split(propsText, ";") {
		if strings.TrimSpace(prop) == "" {
			continue
		}
		k, v, found := strings.Cut(prop, "=")
		k = strings.ToLower(strings.TrimSpace(k))
		if !found || k == "" {
			return "", false, errz.New("databricks: malformed JDBC URL property")
		}
		if _, dup := props[k]; dup {
			return "", false, errz.New("databricks: duplicate JDBC URL property")
		}
		props[k] = v
	}

	if strings.ContainsAny(head, "@?#") {
		return "", false, errz.New("databricks: invalid location")
	}
	hostPort, schema, _ := strings.Cut(head, "/")
	if strings.Contains(schema, "/") {
		return "", false, errz.New("databricks: invalid location")
	}
	u, err := url.Parse(dbxPrefix + hostPort)
	if err != nil {
		// url.Error embeds the input, so it isn't wrapped.
		return "", false, errz.New("databricks: invalid location")
	}
	if u.Hostname() == "" {
		return "", false, errz.New("databricks: location has no host")
	}

	// With no AuthMech, the URL is a token login, as with AuthMech=3.
	if authMech, has := props["authmech"]; has && authMech != "3" {
		return "", false, errz.New(errDBXOnlyPAT)
	}
	uid, pwd := props["uid"], props["pwd"]
	switch {
	case uid != "" && uid != dbxPATUser:
		return "", false, errz.Errorf("databricks: JDBC URL UID must be %q", dbxPATUser)
	case pwd != "" && uid == "":
		return "", false, errz.New("databricks: JDBC URL has PWD but no UID")
	}

	httpPath := props["httppath"]
	if httpPath == "" {
		return "", false, errz.New("databricks: JDBC URL has no httpPath")
	}
	if !strings.HasPrefix(httpPath, "/") {
		httpPath = "/" + httpPath
	}
	path, pathQuery, _ := strings.Cut(httpPath, "?")
	if !dbxHTTPPathRe.MatchString(path) {
		return "", false, errz.New("databricks: location path isn't a Databricks HTTP path")
	}
	pathQuery, wsid, err := extractDBXWorkspaceID(pathQuery)
	if err != nil {
		return "", false, err
	}
	if pathQuery != "" {
		return "", false, errz.New("databricks: JDBC URL httpPath has an unsupported query")
	}
	if path, err = withDBXWorkspaceID(path, wsid); err != nil {
		return "", false, err
	}

	if s := props["connschema"]; s != "" {
		schema = s
	}
	q := url.Values{}
	if catalog := props["conncatalog"]; catalog != "" {
		q.Set("catalog", catalog)
	}
	if schema != "" {
		q.Set("schema", schema)
	}

	var userinfo string
	if pwd != "" {
		userinfo = url.UserPassword(dbxPATUser, pwd).String() + "@"
	}
	return c.build(userinfo, u.Host, u.Port(), path, q.Encode()), true, nil
}

// build returns the canonical location from its parts: userinfo is empty or
// ends with "@", and path and query are escaped. If port is empty, port 443
// is added, unless host contains a placeholder sentinel, since the
// placeholder may carry the port.
func (c dbxClassifier) build(userinfo, host, port, path, query string) string {
	host = strings.TrimSuffix(host, ":")
	if port == "" && !c.hasSentinel(host) {
		host += ":" + dbxDefaultPort
	}
	loc := dbxPrefix + userinfo + host + path
	if query != "" {
		loc += "?" + query
	}
	return loc
}

// hasSentinel reports whether s contains a placeholder sentinel.
func (c dbxClassifier) hasSentinel(s string) bool {
	for _, sentinel := range c.sentinels {
		if strings.Contains(s, sentinel) {
			return true
		}
	}
	return false
}

// isDBXCandidate reports whether rest, a URL-shaped input without its
// scheme, is shaped like a Databricks location: it has "token" userinfo, or
// a host-like authority plus a Databricks HTTP path. It only inspects the
// text: it doesn't validate anything.
func isDBXCandidate(rest string) bool {
	authority, tail := rest, ""
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority, tail = rest[:i], rest[i:]
	}

	hostPort := authority
	if i := strings.LastIndexByte(authority, '@'); i >= 0 {
		user, _, _ := strings.Cut(authority[:i], ":")
		if user == dbxPATUser {
			return true
		}
		hostPort = authority[i+1:]
	}

	path := tail
	if i := strings.IndexAny(tail, "?#"); i >= 0 {
		path = tail[:i]
	}
	if !dbxHTTPPathRe.MatchString(path) {
		return false
	}

	host, port, hasPort := strings.Cut(hostPort, ":")
	return host != "" && (strings.Contains(host, ".") || (hasPort && port != ""))
}

// extractDBXWorkspaceID removes the "o" routing key from rawQuery, and
// returns the remaining query and the key's value, the workspace ID, which
// is empty if there is no "o" key. The other parameters are kept as they
// are, in order.
func extractDBXWorkspaceID(rawQuery string) (query, wsid string, err error) {
	if rawQuery == "" {
		return "", "", nil
	}

	var kept []string
	var found bool
	for _, pair := range strings.Split(rawQuery, "&") {
		k, v, _ := strings.Cut(pair, "=")
		if key, kerr := url.QueryUnescape(k); kerr != nil || key != "o" {
			kept = append(kept, pair)
			continue
		}
		if found {
			return "", "", errz.New("databricks: workspace ID is duplicated")
		}
		found = true
		if wsid, err = url.QueryUnescape(v); err != nil || !dbxWorkspaceIDRe.MatchString(wsid) {
			return "", "", errz.New("databricks: invalid workspace ID")
		}
	}
	return strings.Join(kept, "&"), wsid, nil
}

// withDBXWorkspaceID returns the escaped HTTP path with the encoded ?o=
// suffix for workspace ID wsid appended. If wsid is empty, path is returned
// unchanged. It is an error if path is empty or "/", since the suffix
// belongs to an HTTP path, or if path already has the suffix.
func withDBXWorkspaceID(path, wsid string) (string, error) {
	if wsid == "" {
		return path, nil
	}
	if path == "" || path == "/" {
		return "", errz.New("databricks: workspace ID given without an HTTP path")
	}
	if strings.Contains(strings.ToUpper(path), strings.ToUpper(dbxOSuffix)) {
		return "", errz.New("databricks: workspace ID is duplicated")
	}
	return path + dbxOSuffix + wsid, nil
}

// hasPrefixFold is strings.HasPrefix, ignoring case.
func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// shortDatabricks returns the short form of a parsed databricks:// location:
// the host, with the port unless it's the default 443; the compute ID, which is
// the last non-empty segment of the HTTP path (the warehouse ID, or the cluster
// ID); then the catalog and schema parameters, whichever are set, as a query
// string. The user is shown only if it isn't the PAT user "token". Other query
// parameters aren't shown, and neither is the workspace ID (a "?o=<id>" suffix
// or cluster path segment), which is routing detail. The compute ID is
// path-escaped and the values are query-escaped, so a "/", "?" or control
// character in the compute ID, or a reserved or control character in a value,
// can't move a boundary or split the line.
func shortDatabricks(u *url.URL) string {
	sb := strings.Builder{}
	if u.User != nil {
		if name := u.User.Username(); name != "" && name != dbxPATUser {
			sb.WriteString(name)
			sb.WriteString("@")
		}
	}

	if u.Port() == dbxDefaultPort {
		// Trim the port from u.Host rather than use u.Hostname, which
		// drops the brackets of an IPv6 address.
		sb.WriteString(strings.TrimSuffix(u.Host, ":"+dbxDefaultPort))
	} else {
		sb.WriteString(u.Host)
	}

	// Split the escaped path, so that an encoded "/" inside a segment doesn't
	// move a segment boundary, then decode each segment. Strip the
	// workspace-ID suffix from the last segment before dropping empty ones:
	// sq stores ".../<id>/?o=<wsid>" as ".../<id>/%3Fo%3D<wsid>", and the
	// driver decodes any other encoding of "?o=" to the same routing suffix.
	segs := strings.Split(u.EscapedPath(), "/")
	for i, seg := range segs {
		if dec, err := url.PathUnescape(seg); err == nil {
			segs[i] = dec
		}
	}
	segs[len(segs)-1] = dbxDecodedOSuffixRe.ReplaceAllString(segs[len(segs)-1], "")
	for len(segs) > 0 && segs[len(segs)-1] == "" {
		segs = segs[:len(segs)-1]
	}
	if len(segs) > 0 {
		sb.WriteString("/")
		sb.WriteString(url.PathEscape(segs[len(segs)-1]))
	}

	sep := "?"
	q := dbxQuery(u.RawQuery)
	for _, key := range []string{"catalog", "schema"} {
		if v := q[key]; v != "" {
			sb.WriteString(sep)
			sb.WriteString(key)
			sb.WriteString("=")
			sb.WriteString(url.QueryEscape(v))
			sep = "&"
		}
	}

	return sb.String()
}

// dbxQuery returns the first value of each key in rawQuery. Like the
// Databricks driver's own parser, it splits only on "&", so a raw ";" in a
// value is kept, unlike url.ParseQuery, which drops the whole pair. Pairs that
// don't unescape are skipped.
func dbxQuery(rawQuery string) map[string]string {
	m := map[string]string{}
	for _, pair := range strings.Split(rawQuery, "&") {
		rawK, rawV, _ := strings.Cut(pair, "=")
		k, err := url.QueryUnescape(rawK)
		if err != nil {
			continue
		}
		v, err := url.QueryUnescape(rawV)
		if err != nil {
			continue
		}
		if _, ok := m[k]; !ok {
			m[k] = v
		}
	}
	return m
}
