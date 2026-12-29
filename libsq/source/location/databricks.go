package location

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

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
	// and an input with one is likely to be invalid. In a JDBC URL's
	// properties and schema, a "%" is literal, not the start of an escape,
	// except in the httpPath workspace ID. In its host and port, "%" starts
	// an escape, and classifyJDBC rejects a partial escape before a
	// placeholder there.
	sw := sentinelSwap{swapped: input}
	if refsErr == nil && len(refs) > 0 {
		jdbc := hasPrefixFold(input, "jdbc:databricks://") || hasPrefixFold(input, "jdbc:spark://")
		if got, swapOK := swapSentinels(input, !jdbc); swapOK {
			sw = got
		}
	}

	c := dbxClassifier{sentinels: sw.sentinels, pure: sw.pure}
	loc, ok, err = c.classify(sw.swapped)
	switch {
	case err != nil:
		return "", false, err
	case !ok && strict:
		return "", false, errz.New("databricks: location isn't a Databricks location")
	case !ok:
		return "", false, nil
	}

	if loc, ok = sw.restore(loc); !ok {
		return "", false, errz.New("databricks: invalid location")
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

	// pure are the sentinels that stand for a placeholder alone, and not
	// also a partial percent-escape before it. See sentinelSwap.
	pure []string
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
	if hasEscapedBracket(u) {
		return "", false, errz.New("databricks: invalid location")
	}
	if u.User != nil && u.User.Username() != dbxPATUser {
		return "", false, errz.Errorf("databricks: userinfo user must be %q", dbxPATUser)
	}

	path := u.EscapedPath()
	if !canonical && !dbxHTTPPathRe.MatchString(path) {
		return "", false, errz.New("databricks: location path isn't a Databricks HTTP path")
	}

	query, wsid, err := c.extractDBXWorkspaceID(u.RawQuery)
	if err != nil {
		return "", false, err
	}
	if path, err = withDBXWorkspaceID(path, wsid); err != nil {
		return "", false, err
	}

	// The userinfo and host are kept as typed. url.Parse decodes them, and
	// writing them back from u wouldn't escape every decoded character: a
	// "$" decoded from "%24" would join a placeholder's "$" to form "$$",
	// the escape for a literal "$".
	userinfo, host := dbxAuthority(rest)
	return c.build(userinfo, host, u.Port(), path, query), true, nil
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
	if strings.Contains(schema, "/") || c.hasPartialEscapeBefore(hostPort) {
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
	if hasEscapedBracket(u) {
		return "", false, errz.New("databricks: invalid location")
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
	pathQuery, wsid, err := c.extractDBXWorkspaceID(pathQuery)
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
	// The host is kept as typed, as in classifyURL.
	return c.build(userinfo, hostPort, u.Port(), path, q.Encode()), true, nil
}

// build returns the canonical location from its parts: userinfo is empty or
// ends with "@", host includes any port, and every part is escaped. The
// callers pass the host, and in URL forms the userinfo, as typed, so that
// classifying the canonical location yields the same location. If port is
// empty, port 443 is added, unless host contains a placeholder sentinel, since
// the placeholder may carry the port.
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

// hasPartialEscape reports whether s contains a sentinel that stands for a
// partial percent-escape as well as a placeholder.
func (c dbxClassifier) hasPartialEscape(s string) bool {
	for _, sentinel := range c.sentinels {
		if !slices.Contains(c.pure, sentinel) && strings.Contains(s, sentinel) {
			return true
		}
	}
	return false
}

// hasPartialEscapeBefore reports whether s contains a sentinel right after a
// partial percent-escape, as in "h%C" plus a sentinel. ClassifyDatabricks
// swaps a JDBC URL's placeholders without their partial escapes, since "%"
// is literal in its properties. In the host and port, though, "%" starts an
// escape, which the placeholder's value would complete. That value isn't
// known until the placeholder is resolved, so the host can't be checked.
func (c dbxClassifier) hasPartialEscapeBefore(s string) bool {
	for _, sentinel := range c.sentinels {
		if i := strings.Index(s, sentinel); i >= 0 && partialEscapeStart(s[:i]) < i {
			return true
		}
	}
	return false
}

// dbxAuthority returns the userinfo and host (with any port) of rest, a
// URL-shaped input without its scheme, as typed: userinfo is empty, or ends
// with "@". It splits rest as url.Parse does, so it must only be called on
// input that url.Parse accepts, and that has no fragment.
func dbxAuthority(rest string) (userinfo, host string) {
	host = rest
	if i := strings.IndexAny(rest, "/?"); i >= 0 {
		host = rest[:i]
	}
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		userinfo, host = host[:i+1], host[i+1:]
	}
	return userinfo, host
}

// hasEscapedBracket reports whether u's host has a "[" or "]" other than the
// brackets of an IPv6 address, as an IPv6 zone can hold when escaped. The
// canonical location keeps the escape, but the driver writes the host back
// decoded, which it can't then parse.
func hasEscapedBracket(u *url.URL) bool {
	return strings.Count(u.Host, "[") > 1 || strings.Count(u.Host, "]") > 1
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
// are, in order. A workspace ID holding a sentinel that stands for a partial
// percent-escape is invalid, since the escape's value isn't known.
func (c dbxClassifier) extractDBXWorkspaceID(rawQuery string) (query, wsid string, err error) {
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
		if wsid, err = url.QueryUnescape(v); err != nil || !dbxWorkspaceIDRe.MatchString(wsid) ||
			c.hasPartialEscape(wsid) {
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

// dbxCloudDomains are the domains of Databricks workspace hosts on AWS, GCP
// and Azure. shortDatabricks drops them, leaving the workspace name, such as
// "dbc-1a2b3c4d-5e6f" or "adb-1234567890123456.7".
var dbxCloudDomains = []string{
	".cloud.databricks.com",
	".gcp.databricks.com",
	".azuredatabricks.net",
}

// shortDatabricks returns the short form of a parsed databricks:// location,
// "[user@]workspace[:port][/catalog[.schema]]":
//
//   - The user is shown only if it isn't the PAT user "token".
//   - The workspace is the host, less a trailing "." and a known cloud domain
//     (dbxCloudDomains). Any other host keeps its domain.
//   - The port is shown only if it isn't the default 443. An empty port, as
//     in "host:", is ignored.
//   - The catalog and schema follow a "/", joined by ".". A schema with no
//     catalog is shown as "/?schema=<schema>".
//
// The HTTP path (the warehouse or cluster ID and the workspace ID) and other
// query parameters aren't shown: they say how sq connects, not which data the
// source holds. "sq ls -v" shows the full location. The user is query-escaped,
// the catalog and schema are escaped by dbxEscapeName, and a non-printing
// character in the host is percent-encoded, so no part can move a boundary or
// split the line.
func shortDatabricks(u *url.URL) string {
	// Trim the port from u.Host rather than use u.Hostname, which drops the
	// brackets of an IPv6 address.
	host, port := u.Host, u.Port()
	switch {
	case port != "":
		host = strings.TrimSuffix(host, ":"+port)
	case strings.HasSuffix(host, "]:") || strings.Count(host, ":") == 1:
		// An empty port. Leave the colons of an unbracketed IPv6 address.
		host = strings.TrimSuffix(host, ":")
	}
	q := dbxQuery(u.RawQuery)
	return joinDatabricks(url.QueryEscape(u.User.Username()), dbxEscapeHost(host), port,
		dbxEscapeName(q["catalog"]), dbxEscapeName(q["schema"]))
}

// joinDatabricks returns what shortDatabricks does, from the parts, which are escaped already.
// Any of them other than host can be empty.
func joinDatabricks(user, host, port, catalog, schema string) string {
	sb := strings.Builder{}
	if user != "" && user != dbxPATUser {
		sb.WriteString(user)
		sb.WriteString("@")
	}

	if len(host) > 1 && !strings.HasSuffix(host, "]") {
		// A trailing "." marks a fully qualified domain name.
		host = strings.TrimSuffix(host, ".")
	}
	for _, domain := range dbxCloudDomains {
		if len(host) > len(domain) && hasSuffixFold(host, domain) {
			host = host[:len(host)-len(domain)]
			break
		}
	}
	sb.WriteString(host)
	if port != "" && port != dbxDefaultPort {
		sb.WriteString(":")
		sb.WriteString(port)
	}

	switch {
	case catalog != "":
		sb.WriteString("/")
		sb.WriteString(catalog)
		if schema != "" {
			sb.WriteString(".")
			sb.WriteString(schema)
		}
	case schema != "":
		sb.WriteString("/?schema=")
		sb.WriteString(schema)
	}

	return sb.String()
}

// shortDatabricks is like the function shortDatabricks, for text, which p was parsed from. What
// display masks in a part is masked here too.
func (p parsed) shortDatabricks(text string) string {
	const mask = "xxxxx"
	var user, host, port, catalog, schema string
	for _, pt := range p.parts {
		switch pt.kind {
		case partUser:
			tail := p.userTail(pt.span)
			user = p.escapeLiteral(text, span{pt.start, tail.start}, false, url.QueryEscape)
			if tail.start < tail.end {
				user += mask
			}
		case partHost:
			host = p.escapeLiteral(text, pt.span, false, dbxEscapeHost)
			if text[pt.start-1] == '[' {
				host = "[" + host + "]"
			}
		case partPort:
			port = text[pt.start:pt.end]
		case partParam:
			if pt.bare {
				continue
			}
			value := mask
			if !p.isSecret(pt) {
				value = p.escapeLiteral(text, pt.span, true, dbxEscapeName)
			}
			// The driver reads these two names only in lower case.
			name, _ := decodeURL(p.shape, span{pt.whole.start, pt.start - len("=")}, true)
			switch {
			case name == "catalog" && catalog == "":
				catalog = value
			case name == "schema" && schema == "":
				schema = value
			}
		case partPassword, partDatabase, partFragment, partPath:
		}
	}
	return joinDatabricks(user, host, port, catalog, schema)
}

// escapeLiteral returns the text at sp, percent-decoded and then escaped with escape. Any
// placeholder in it is kept as it is. In a param, "+" is a space.
func (p parsed) escapeLiteral(text string, sp span, isParam bool, escape func(string) string) string {
	var sb strings.Builder
	addLiteral := func(end int) {
		literal := text[sp.start:end]
		if isParam {
			literal = strings.ReplaceAll(literal, "+", " ")
		}
		sb.WriteString(escape(decodeEscapes(literal)))
	}
	for _, ref := range p.refs {
		if ref.start >= sp.start && ref.end <= sp.end {
			addLiteral(ref.start)
			sb.WriteString(text[ref.start:ref.end])
			sp.start = ref.end
		}
	}
	addLiteral(sp.end)
	return sb.String()
}

// dbxEscapeName escapes a catalog or schema name for shortDatabricks: every
// byte other than a letter, digit, "-", "_" or "~" is percent-encoded. A "."
// is encoded too, so it can't be mistaken for the catalog.schema separator.
func dbxEscapeName(name string) string {
	s := url.QueryEscape(name)
	s = strings.ReplaceAll(s, "+", "%20")
	return strings.ReplaceAll(s, ".", "%2E")
}

// dbxEscapeHost percent-encodes the UTF-8 bytes of each rune in host that
// isn't a printable, non-space character, such as a control character, a line
// separator or a bidi control, and each byte that isn't valid UTF-8. A "%" is
// encoded too, so it can't be mistaken for the start of an escape. Other
// characters are kept, so the host stays readable.
func dbxEscapeHost(host string) string {
	var sb strings.Builder
	for i := 0; i < len(host); {
		r, size := utf8.DecodeRuneInString(host[i:])
		if (r == utf8.RuneError && size == 1) || r == ' ' || r == '%' || !unicode.IsPrint(r) {
			for _, b := range []byte(host[i : i+size]) {
				fmt.Fprintf(&sb, "%%%02X", b)
			}
		} else {
			sb.WriteString(host[i : i+size])
		}
		i += size
	}
	return sb.String()
}

// hasSuffixFold is strings.HasSuffix, ignoring case.
func hasSuffixFold(s, suffix string) bool {
	return len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix)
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
