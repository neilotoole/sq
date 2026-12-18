package dbxfixture

// The response shapes below were observed on 2026-12-09 in a Databricks
// Free Edition workspace with a SQL warehouse running version 2026.47.
//
//   - A duplicate CREATE CATALOG statement returns HTTP 200 with state
//     FAILED, error_code BAD_REQUEST, and a message beginning
//     "[CATALOG_ALREADY_EXISTS]".
//   - GET and DELETE of a missing catalog return HTTP 404 with error_code
//     CATALOG_DOES_NOT_EXIST.
//   - A statement submitted with wait_timeout "0s" returns its statement ID
//     in about 0.25 s, with state PENDING.
//   - Canceling a statement that already finished returns HTTP 200.
//   - GET of a missing statement returns HTTP 404 with error_code NOT_FOUND
//     (observed 2026-12-09); an unknown endpoint returns HTTP 404 with an
//     empty body.
//   - The catalog list pages with next_page_token.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// errCatalogExists is returned by client.createCatalog when the catalog
// already exists.
var errCatalogExists = errors.New("catalog already exists")

// errCleanupFailed is in the chain of an error from client.exec when a
// statement could not be confirmed finished after it was canceled.
var errCleanupFailed = errors.New("statement cleanup failed")

// Statement states reported by the Statement Execution API.
const (
	statePending   = "PENDING"
	stateRunning   = "RUNNING"
	stateSucceeded = "SUCCEEDED"
	stateFailed    = "FAILED"
	stateCanceled  = "CANCELED"
	stateClosed    = "CLOSED"
)

// catalogInfo is the part of a Unity Catalog catalog the fixture uses.
type catalogInfo struct {
	CreatedAt time.Time
	Name      string
	Comment   string
}

// client talks to a Databricks workspace through the Statement Execution
// and Unity Catalog REST APIs.
type client struct {
	cfg     *Config
	hc      *http.Client
	baseURL string

	// pollEvery is how often a running statement is polled.
	pollEvery time.Duration

	// submitTimeout bounds a statement submission request.
	submitTimeout time.Duration

	// drainTimeout bounds canceling a statement and waiting for it to reach
	// a final state.
	drainTimeout time.Duration

	// getAttempts is how many times a GET is tried.
	getAttempts int

	// backoff is the wait before a GET's second attempt; each later wait
	// grows by the same amount.
	backoff time.Duration
}

// newClient returns a client for the workspace in cfg. If hc is nil, a
// client with a 2-minute request timeout is used.
func newClient(cfg *Config, hc *http.Client) *client {
	if hc == nil {
		hc = &http.Client{Timeout: 2 * time.Minute}
	}
	// Never follow redirects: a 307 or 308 would replay a statement
	// submission, and a redirect could send the token elsewhere. A redirect
	// is returned as an error response instead.
	hc2 := *hc
	hc2.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	hc = &hc2
	return &client{
		cfg:           cfg,
		hc:            hc,
		baseURL:       "https://" + net.JoinHostPort(cfg.Host, cfg.Port),
		pollEvery:     time.Second,
		submitTimeout: time.Minute,
		drainTimeout:  30 * time.Second,
		getAttempts:   3,
		backoff:       500 * time.Millisecond,
	}
}

// apiError is an error response from the REST API.
type apiError struct {
	Code    string `json:"error_code"`
	Message string `json:"message"`
	Status  int    `json:"-"`
}

func (e *apiError) Error() string {
	return fmt.Sprintf("Databricks API: HTTP %d: %s: %s", e.Status, e.Code, e.Message)
}

// stmtResponse is a Statement Execution API response.
type stmtResponse struct {
	Manifest    *stmtManifest `json:"manifest"`
	Result      *stmtResult   `json:"result"`
	Status      stmtStatus    `json:"status"`
	StatementID string        `json:"statement_id"`
}

// stmtStatus is a statement's status.
type stmtStatus struct {
	Error *stmtStatusError `json:"error"`
	State string           `json:"state"`
}

// stmtStatusError is the error of a statement that did not succeed.
type stmtStatusError struct {
	Code    string `json:"error_code"`
	Message string `json:"message"`
}

// stmtManifest describes a statement's result.
type stmtManifest struct {
	TotalChunkCount int `json:"total_chunk_count"`
}

// stmtResult is a statement's inline result chunk.
type stmtResult struct {
	NextChunkIndex *int        `json:"next_chunk_index"`
	DataArray      [][]*string `json:"data_array"`
}

// stmtError is a statement that ended in a state other than SUCCEEDED.
type stmtError struct {
	ID      string
	State   string
	Code    string
	Message string
}

func (e *stmtError) Error() string {
	s := "statement " + e.ID + " " + e.State
	if e.Code != "" {
		s += ": " + e.Code
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

// isActive reports whether a statement state means the statement may still
// run.
func isActive(state string) bool {
	return state == statePending || state == stateRunning
}

// isFinal reports whether a statement state is one of the explicit final
// states. A missing or unknown state is neither active nor final.
func isFinal(state string) bool {
	switch state {
	case stateSucceeded, stateFailed, stateCanceled, stateClosed:
		return true
	default:
		return false
	}
}

// exec runs stmt and returns the rows of its first result chunk. A result
// with more than one chunk is an error: exec serves DDL, inserts and small
// reads. Catalog and schema set the statement's default namespace; either
// may be empty.
//
// If ctx is already done, exec returns its error without submitting. The
// statement is submitted once, never retried, under a context detached from
// ctx, so that canceling ctx cannot discard the statement ID. If ctx is
// done, or polling fails, or the statement reports an unknown state, after
// the statement was accepted, exec cancels the statement and waits for it to
// reach a final state before returning. For a failure other than ctx being
// done, exec calls onFail (if non-nil) before that wait, so that the caller
// can stop scheduling sibling statements at once.
func (c *client) exec(ctx context.Context, catalog, schema, stmt string, onFail func()) ([][]*string, error) {
	if err := ctx.Err(); err != nil {
		return nil, errz.Err(err)
	}

	req := map[string]string{
		"warehouse_id":    c.cfg.WarehouseID,
		"statement":       stmt,
		"wait_timeout":    "0s",
		"on_wait_timeout": "CONTINUE",
		"format":          "JSON_ARRAY",
		"disposition":     "INLINE",
	}
	if catalog != "" {
		req["catalog"] = catalog
	}
	if schema != "" {
		req["schema"] = schema
	}

	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.submitTimeout)
	var resp stmtResponse
	err := c.do(sctx, http.MethodPost, "/api/2.0/sql/statements", req, &resp)
	cancel()
	if err != nil {
		return nil, errz.Wrap(err, "submit statement")
	}
	if resp.StatementID == "" {
		return nil, errz.New("submit statement: response has no statement ID")
	}

	id := resp.StatementID
	fail := func(cause error) error {
		if onFail != nil {
			onFail()
		}
		return c.abort(id, cause)
	}
	for !isFinal(resp.Status.State) {
		if !isActive(resp.Status.State) {
			return nil, fail(errz.Errorf("statement %s: unknown state {%s}", id,
				c.cfg.Redact(resp.Status.State)))
		}
		select {
		case <-ctx.Done():
			return nil, c.abort(id, errz.Err(ctx.Err()))
		case <-time.After(c.pollEvery):
		}

		// A fresh response each time: decoding into the previous one would
		// keep its state if the server omitted the field.
		resp = stmtResponse{}
		if err = c.get(ctx, "/api/2.0/sql/statements/"+id, &resp); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				// get joins ctx's error, unless ctx ended after get returned.
				if !errors.Is(err, ctxErr) {
					err = errors.Join(errz.Err(ctxErr), err)
				}
				return nil, c.abort(id, errz.Wrapf(err, "poll statement %s", id))
			}
			return nil, fail(errz.Wrapf(err, "poll statement %s", id))
		}
	}

	return c.result(&resp)
}

// result returns the rows of a statement in a final state.
func (c *client) result(resp *stmtResponse) ([][]*string, error) {
	if resp.Status.State != stateSucceeded {
		e := &stmtError{ID: c.cfg.Redact(resp.StatementID), State: c.cfg.Redact(resp.Status.State)}
		if resp.Status.Error != nil {
			e.Code = c.cfg.Redact(resp.Status.Error.Code)
			e.Message = c.cfg.Redact(resp.Status.Error.Message)
		}
		return nil, errz.Err(e)
	}
	if (resp.Manifest != nil && resp.Manifest.TotalChunkCount > 1) ||
		(resp.Result != nil && resp.Result.NextChunkIndex != nil) {
		return nil, errz.Errorf("statement %s: result has more than one chunk", resp.StatementID)
	}
	if resp.Result == nil {
		return nil, nil
	}
	return resp.Result.DataArray, nil
}

// abort cancels statement id and waits, within c.drainTimeout, for it to
// reach a final state. It returns cause, annotated if the statement could
// not be confirmed finished.
func (c *client) abort(id string, cause error) error {
	ctx, cancel := context.WithTimeout(context.Background(), c.drainTimeout)
	defer cancel()

	var cancelErr error
	if err := c.do(ctx, http.MethodPost, "/api/2.0/sql/statements/"+id+"/cancel", nil, nil); err != nil {
		cancelErr = err
	}

	for {
		var resp stmtResponse
		err := c.get(ctx, "/api/2.0/sql/statements/"+id, &resp)
		if (err == nil && isFinal(resp.Status.State)) || isStatementGone(err) {
			return cause
		}
		select {
		case <-ctx.Done():
			detail := "still running after cancel"
			if cancelErr != nil {
				detail = "cancel: " + c.cfg.Redact(cancelErr.Error())
			}
			return errors.Join(cause, errz.Wrapf(errCleanupFailed, "statement %s: %s", id, detail))
		case <-time.After(c.pollEvery):
		}
	}
}

// getCatalog returns the named catalog, or nil if it does not exist.
func (c *client) getCatalog(ctx context.Context, name string) (*catalogInfo, error) {
	if err := ValidateCatalogName(name); err != nil {
		return nil, err
	}

	var resp catalogResponse
	err := c.get(ctx, "/api/2.1/unity-catalog/catalogs/"+name, &resp)
	if isCatalogNotFound(err) {
		return nil, nil //nolint:nilnil // Missing is not an error.
	}
	if err != nil {
		return nil, errz.Wrapf(err, "get catalog {%s}", name)
	}
	info := resp.info()
	return &info, nil
}

// catalogResponse is a Unity Catalog catalog.
type catalogResponse struct {
	Name      string `json:"name"`
	Comment   string `json:"comment"`
	CreatedAt int64  `json:"created_at"`
}

// info returns r as a catalogInfo. A missing or invalid created_at gives a
// zero CreatedAt, which the fixture treats as unknown: the sweep never
// deletes such a catalog, and Ensure judges its build by the marker alone.
func (r catalogResponse) info() catalogInfo {
	info := catalogInfo{Name: r.Name, Comment: r.Comment}
	if r.CreatedAt > 0 {
		info.CreatedAt = time.UnixMilli(r.CreatedAt).UTC()
	}
	return info
}

// listCatalogs returns every catalog in the metastore, following
// next_page_token until it is empty.
func (c *client) listCatalogs(ctx context.Context) ([]catalogInfo, error) {
	var (
		infos []catalogInfo
		token string
	)
	for {
		q := url.Values{"max_results": {"100"}}
		if token != "" {
			q.Set("page_token", token)
		}
		var resp struct {
			NextPageToken string            `json:"next_page_token"`
			Catalogs      []catalogResponse `json:"catalogs"`
		}
		if err := c.get(ctx, "/api/2.1/unity-catalog/catalogs?"+q.Encode(), &resp); err != nil {
			return nil, errz.Wrap(err, "list catalogs")
		}
		for _, r := range resp.Catalogs {
			infos = append(infos, r.info())
		}
		if resp.NextPageToken == "" {
			return infos, nil
		}
		token = resp.NextPageToken
	}
}

// createCatalog creates the named catalog with the given comment. If the
// catalog already exists, the returned error wraps errCatalogExists.
func (c *client) createCatalog(ctx context.Context, name, comment string) error {
	if err := ValidateCatalogName(name); err != nil {
		return err
	}
	_, err := c.exec(ctx, "", "", "CREATE CATALOG "+name+" COMMENT "+quote(comment), nil)
	if err != nil {
		var se *stmtError
		if errors.As(err, &se) && strings.Contains(se.Message, "[CATALOG_ALREADY_EXISTS]") {
			return errz.Wrapf(errCatalogExists, "create catalog {%s}", name)
		}
		return errz.Wrapf(err, "create catalog {%s}", name)
	}
	return nil
}

// setComment sets the named catalog's comment.
func (c *client) setComment(ctx context.Context, name, comment string) error {
	if err := ValidateCatalogName(name); err != nil {
		return err
	}
	if _, err := c.exec(ctx, "", "", "COMMENT ON CATALOG "+name+" IS "+quote(comment), nil); err != nil {
		return errz.Wrapf(err, "set comment of catalog {%s}", name)
	}
	return nil
}

// deleteCatalog deletes the named catalog and everything in it. A catalog
// that does not exist is not an error.
func (c *client) deleteCatalog(ctx context.Context, name string) error {
	if err := ValidateCatalogName(name); err != nil {
		return err
	}
	err := c.do(ctx, http.MethodDelete, "/api/2.1/unity-catalog/catalogs/"+name+"?force=true", nil, nil)
	if err != nil && !isCatalogNotFound(err) {
		return errz.Wrapf(err, "delete catalog {%s}", name)
	}
	return nil
}

// quote returns s as a single-quoted SQL string literal. The fixture only
// quotes its own marker comments, which hold no quotes or backslashes.
func quote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `'`, `\'`)
	return "'" + s + "'"
}

// isCatalogNotFound reports whether err says the catalog does not exist. Any
// other 404 (a wrong endpoint, a disabled feature) is a real error.
func isCatalogNotFound(err error) bool {
	ae, ok := errors.AsType[*apiError](err)
	return ok && ae.Status == http.StatusNotFound && ae.Code == "CATALOG_DOES_NOT_EXIST"
}

// isStatementGone reports whether err says the statement no longer exists.
// Any other 404 (a wrong endpoint answers with an empty body) is a real
// error: it cannot confirm that the statement finished.
func isStatementGone(err error) bool {
	ae, ok := errors.AsType[*apiError](err)
	return ok && ae.Status == http.StatusNotFound && ae.Code == "NOT_FOUND"
}

// get performs a GET, retrying on network errors and on HTTP 429 and 5xx.
//
// Each attempt decodes into a zeroed out, so that fields from an attempt
// that failed partway through decoding cannot survive into a later one. If
// ctx ends, the returned error carries its error.
func (c *client) get(ctx context.Context, path string, out any) error {
	withCtx := func(err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
			return errors.Join(errz.Err(ctxErr), err)
		}
		return err
	}
	for attempt := 1; ; attempt++ {
		if out != nil {
			reflect.ValueOf(out).Elem().SetZero()
		}
		err := c.do(ctx, http.MethodGet, path, nil, out)
		if err == nil {
			return nil
		}
		if !retryable(err) || ctx.Err() != nil || attempt >= c.getAttempts {
			return withCtx(err)
		}
		select {
		case <-ctx.Done():
			return withCtx(err)
		case <-time.After(time.Duration(attempt) * c.backoff):
		}
	}
}

// retryable reports whether a failed GET may be retried.
func retryable(err error) bool {
	if ae, ok := errors.AsType[*apiError](err); ok {
		return ae.Status == http.StatusTooManyRequests || ae.Status >= http.StatusInternalServerError
	}
	return true
}

// do performs one request. If body is non-nil, it is sent as JSON. If out is
// non-nil, a successful response is decoded into it. Errors never contain
// the access token.
func (c *client) do(ctx context.Context, method, path string, body, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return errz.Err(err)
		}
		rdr = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rdr)
	if err != nil {
		return errz.New(c.cfg.Redact(err.Error()))
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return errz.Wrapf(ctxErr, "%s %s", method, redactPath(path))
		}
		return errz.Errorf("%s %s: %s", method, redactPath(path), c.cfg.Redact(err.Error()))
	}
	defer resp.Body.Close()

	b, err := io.ReadAll(resp.Body)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return errz.Wrapf(ctxErr, "%s %s: read response", method, redactPath(path))
		}
		return errz.Errorf("%s %s: read response: %s", method, redactPath(path), c.cfg.Redact(err.Error()))
	}

	if resp.StatusCode >= http.StatusMultipleChoices {
		ae := &apiError{Status: resp.StatusCode}
		if json.Unmarshal(b, ae) != nil || (ae.Code == "" && ae.Message == "") {
			ae.Message = string(b)
		}
		ae.Message = c.cfg.Redact(ae.Message)
		ae.Code = c.cfg.Redact(ae.Code)
		return errz.Err(ae)
	}

	if out != nil {
		if err = json.Unmarshal(b, out); err != nil {
			return errz.Errorf("%s %s: decode response: %s", method, redactPath(path), err)
		}
	}
	return nil
}

// redactPath returns path without its query string.
func redactPath(path string) string {
	if i := strings.IndexByte(path, '?'); i >= 0 {
		return path[:i]
	}
	return path
}
