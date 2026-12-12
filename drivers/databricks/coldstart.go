package databricks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// A SQL warehouse that is stopped starts when a session asks it to run a
// statement. Until it's running, the statement waits, with no distinct error
// from the server, so a connect that times out during a cold start fails
// with only "context deadline exceeded". On a failure, Open and Ping ask the
// REST API for the warehouse's state, and if the warehouse is starting or
// stopped, the error says so.

// coldStartTimeout bounds the warehouse state lookup.
const coldStartTimeout = 5 * time.Second

// maxStateBody caps how much of the state response is read.
const maxStateBody = 1 << 20

// warehouseIDRe matches a warehouse ID.
var warehouseIDRe = regexp.MustCompile(`^[A-Za-z0-9]+$`)

// routingSuffixRe matches the "?o=<workspace-id>" routing suffix that sq add
// writes into the HTTP path, in its decoded or percent-encoded form.
var routingSuffixRe = regexp.MustCompile(`(?:\?o=|%3[Ff]o%3[Dd])[0-9]+$`)

// dsnParts holds what the warehouse state lookup needs from a location.
type dsnParts struct {
	// hc is the HTTP client for the lookup. If nil, a default client is
	// used.
	hc *http.Client

	// host is the workspace host, with its port.
	host string

	// token is the personal access token.
	token string

	// httpPath is the location's HTTP path, for example
	// /sql/1.0/warehouses/abc.
	httpPath string

	// timeout bounds the lookup. If zero, coldStartTimeout is used.
	timeout time.Duration
}

// dsnPartsOf returns the dsnParts of the sq location loc. If loc doesn't
// parse, it returns the zero value, for which diagnoseColdStart makes no
// lookup.
func dsnPartsOf(loc string) dsnParts {
	u, _, err := parseLocation(loc, false)
	if err != nil {
		return dsnParts{}
	}
	token, _ := u.User.Password()
	return dsnParts{host: u.Host, token: token, httpPath: u.Path}
}

// warehouseID returns the warehouse ID of HTTP path httpPath, which must be
// a SQL warehouse path, /sql/1.0/warehouses/<id> or the older
// /sql/1.0/endpoints/<id>, optionally with the "?o=<workspace-id>" routing
// suffix, decoded or percent-encoded. For any other path, such as a
// cluster's, it returns false.
func warehouseID(httpPath string) (string, bool) {
	httpPath = routingSuffixRe.ReplaceAllString(httpPath, "")
	segs := strings.Split(strings.TrimPrefix(httpPath, "/"), "/")
	if len(segs) != 4 || segs[0] != "sql" || segs[1] != "1.0" ||
		(segs[2] != "warehouses" && segs[2] != "endpoints") || !warehouseIDRe.MatchString(segs[3]) {
		return "", false
	}
	return segs[3], true
}

// warehouseState returns the state of SQL warehouse warehouseID, for example
// "RUNNING" or "STARTING", from the REST API of workspace host, using
// personal access token token. The returned error never includes the token.
func warehouseState(ctx context.Context, host, token, warehouseID string, hc *http.Client) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://"+host+"/api/2.0/sql/warehouses/"+warehouseID, nil)
	if err != nil {
		return "", errz.New("databricks: warehouse state: invalid request")
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := hc.Do(req)
	if err != nil {
		return "", errz.Wrap(err, "databricks: warehouse state")
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", errz.Errorf("databricks: warehouse state: HTTP %d", resp.StatusCode)
	}

	var body struct {
		State string `json:"state"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, maxStateBody)).Decode(&body); err != nil {
		return "", errz.Wrap(err, "databricks: warehouse state: decode response")
	}
	return body.State, nil
}

// diagnoseColdStart returns err, the error of a failed Open or Ping, wrapped
// with a diagnosis if the failure looks like a cold start: p's HTTP path is a
// SQL warehouse's, and the warehouse is starting or stopped. Otherwise, or if
// the state lookup fails, it returns err unchanged. The lookup has its own
// timeout, so it runs even if ctx's deadline has passed, as it has after a
// connect timeout. It's skipped if ctx was canceled.
func diagnoseColdStart(ctx context.Context, p dsnParts, err error) error {
	if err == nil || errors.Is(ctx.Err(), context.Canceled) {
		return err
	}
	id, ok := warehouseID(p.httpPath)
	if !ok || p.host == "" || p.token == "" {
		return err
	}

	hc := p.hc
	if hc == nil {
		hc = &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	timeout := p.timeout
	if timeout <= 0 {
		timeout = coldStartTimeout
	}
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()

	state, lerr := warehouseState(lctx, p.host, p.token, id, hc)
	if lerr != nil {
		return err
	}
	switch state {
	case "STARTING", "STOPPED":
		return errz.Wrapf(err, "databricks: warehouse %s is %s", id, strings.ToLower(state))
	default:
		return err
	}
}
