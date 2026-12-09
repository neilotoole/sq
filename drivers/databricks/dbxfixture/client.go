package dbxfixture

// The response shapes below were observed against a Databricks Free Edition
// workspace (Databricks SQL 2026.47) on 2026-12-09:
//
//   - A duplicate CREATE CATALOG statement returns HTTP 200 with state
//     FAILED, error_code BAD_REQUEST, and a message beginning
//     "[CATALOG_ALREADY_EXISTS]".
//   - GET and DELETE of a missing catalog return HTTP 404 with error_code
//     CATALOG_DOES_NOT_EXIST.
//   - A statement submitted with wait_timeout "0s" returns its statement ID
//     in about 0.25 s, with state PENDING.
//   - Cancelling a statement that already finished returns HTTP 200.
//   - The catalog list pages with next_page_token.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
)

// errCatalogExists is returned by client.createCatalog when the catalog
// already exists.
var errCatalogExists = errors.New("catalog already exists")

// Statement states reported by the Statement Execution API.
const (
	statePending   = "PENDING"
	stateRunning   = "RUNNING"
	stateSucceeded = "SUCCEEDED"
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

	// drainTimeout bounds cancelling a statement and waiting for it to reach
	// a final state.
	drainTimeout time.Duration

	// getAttempts is how many times a GET is tried.
	getAttempts int
}

// newClient returns a client for the workspace in cfg. If hc is nil, a
// client with a 2-minute request timeout is used.
func newClient(cfg *Config, hc *http.Client) *client {
	if hc == nil {
		hc = &http.Client{Timeout: 2 * time.Minute}
	}
	return &client{
		cfg:           cfg,
		hc:            hc,
		baseURL:       "https://" + cfg.Host,
		pollEvery:     time.Second,
		submitTimeout: time.Minute,
		drainTimeout:  30 * time.Second,
		getAttempts:   3,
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

// isFinal reports whether a statement state is final.
func isFinal(state string) bool {
	return state != statePending && state != stateRunning
}

// exec runs stmt and returns the rows of its first result chunk. A result
// with more than one chunk is an error: exec serves DDL, inserts and small
// reads. Catalog and schema set the statement's default namespace; either
// may be empty.
//
// If ctx is already done, exec returns its error without submitting. The
// statement is submitted once, never retried, under a context detached from
// ctx, so that cancelling ctx cannot discard the statement ID. If ctx is
// done, or polling fails, after the statement was accepted, exec cancels
// the statement and waits for it to reach a final state before returning.
func (c *client) exec(ctx context.Context, catalog, schema, stmt string) ([][]*string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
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
	for !isFinal(resp.Status.State) {
		select {
		case <-ctx.Done():
			return nil, c.abort(id, ctx.Err())
		case <-time.After(c.pollEvery):
		}

		if err = c.get(ctx, "/api/2.0/sql/statements/"+id, &resp); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, c.abort(id, ctxErr)
			}
			return nil, c.abort(id, errz.Wrapf(err, "poll statement %s", id))
		}
	}

	return c.result(&resp)
}

// result returns the rows of a statement in a final state.
func (c *client) result(resp *stmtResponse) ([][]*string, error) {
	if resp.Status.State != stateSucceeded {
		e := &stmtError{ID: resp.StatementID, State: resp.Status.State}
		if resp.Status.Error != nil {
			e.Code = resp.Status.Error.Code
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

	var resp stmtResponse
	for {
		if err := c.get(ctx, "/api/2.0/sql/statements/"+id, &resp); err == nil && isFinal(resp.Status.State) {
			return cause
		}
		select {
		case <-ctx.Done():
			if cancelErr != nil {
				return errz.Wrapf(cause, "statement %s: cleanup failed: cancel: %s", id,
					c.cfg.Redact(cancelErr.Error()))
			}
			return errz.Wrapf(cause, "statement %s: cleanup failed: still running after cancel", id)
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
	if isNotFound(err) {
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

func (r catalogResponse) info() catalogInfo {
	return catalogInfo{
		Name:      r.Name,
		Comment:   r.Comment,
		CreatedAt: time.UnixMilli(r.CreatedAt).UTC(),
	}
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
	_, err := c.exec(ctx, "", "", "CREATE CATALOG "+name+" COMMENT "+quote(comment))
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
	if _, err := c.exec(ctx, "", "", "COMMENT ON CATALOG "+name+" IS "+quote(comment)); err != nil {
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
	if err != nil && !isNotFound(err) {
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

// isNotFound reports whether err is an HTTP 404 from the API.
func isNotFound(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

// get performs a GET, retrying on network errors and on HTTP 429 and 5xx.
func (c *client) get(ctx context.Context, path string, out any) error {
	var err error
	for attempt := 1; attempt <= c.getAttempts; attempt++ {
		err = c.do(ctx, http.MethodGet, path, nil, out)
		if err == nil || !retryable(err) || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(attempt) * 500 * time.Millisecond):
		}
	}
	return err
}

// retryable reports whether a failed GET may be retried.
func retryable(err error) bool {
	var ae *apiError
	if errors.As(err, &ae) {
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
