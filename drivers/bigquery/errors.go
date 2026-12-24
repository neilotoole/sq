package bigquery

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"cloud.google.com/go/auth"
	"cloud.google.com/go/bigquery"
	"google.golang.org/api/googleapi"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

// The reasons that BigQuery gives for some errors.
const (
	reasonNotFound   = "notFound"
	reasonBytesLimit = "bytesBilledLimitExceeded"
	reasonStopped    = "stopped"
	reasonRateLimit  = "rateLimitExceeded"
)

// maxBytesOption is the key of the option that limits the bytes billed.
const maxBytesOption = "driver.bigquery.max-bytes-billed"

// bytesLimitRe matches the text of an error whose reason is reasonBytesLimit.
var bytesLimitRe = regexp.MustCompile(`limit for bytes billed: (\d+)\. (\d+) or higher required`)

// errw wraps an error returned by database/sql or Google's client, so that the
// stack trace anchors at the sq call site. The error's text becomes BigQuery's
// own message. A "not found" error is returned as a driver.NotExistError,
// whose Name is empty.
func errw(err error) error {
	var (
		httpErr *googleapi.Error
		jobErr  *bigquery.Error
		authErr *auth.Error
		urlErr  *url.Error
	)
	switch {
	case err == nil:
		return nil
	case errz.Has[*apiError](err):
		// errw has already been called.
		return errz.Err(err)
	case errors.As(err, &httpErr):
		reason, msg := "", httpErr.Message
		if len(httpErr.Errors) > 0 {
			reason = httpErr.Errors[0].Reason
			if msg == "" {
				msg = httpErr.Errors[0].Message
			}
		}
		if msg == "" {
			// The body isn't shown, since it's usually an HTML page.
			msg = fmt.Sprintf("HTTP %d %s", httpErr.Code, http.StatusText(httpErr.Code))
		}
		if httpErr.Code == http.StatusNotFound {
			reason = reasonNotFound
		}
		return newAPIError(err, reason, msg)
	case errors.As(err, &jobErr):
		return newAPIError(err, jobErr.Reason, jobErr.Message)
	case errors.As(err, &authErr):
		return newAPIError(err, "", authErrText(authErr))
	case errors.As(err, &urlErr):
		// The URL isn't shown, since an upload's URL lets anyone who has it
		// write to the upload.
		return newAPIError(err, "", "request failed: "+urlErr.Err.Error())
	default:
		return errz.Err(err)
	}
}

// apiError is a failed request, or an error reported by BigQuery or Google's
// login server. It replaces the text of Google's client, which decorates the
// message, and can contain the whole response.
type apiError struct {
	err error
	msg string
}

// Error implements error.
func (e *apiError) Error() string { return "bigquery: " + e.msg }

// Unwrap returns the error from Google's client.
func (e *apiError) Unwrap() error { return e.err }

// newAPIError returns err with BigQuery's reason and message.
func newAPIError(err error, reason, msg string) error {
	if reason == reasonBytesLimit {
		if m := bytesLimitRe.FindStringSubmatch(msg); m != nil {
			msg = fmt.Sprintf("the query needs %s bytes, which is over the limit of %s bytes billed", m[2], m[1])
		}
		msg += " (" + maxBytesOption + ")"
	}

	err = &apiError{err: err, msg: msg}
	if reason == reasonNotFound {
		return driver.NewNotExistError(err, "")
	}
	return errz.Err(err, errz.Skip(1))
}

// authErrText returns the text of err, a login server's refusal. The response
// isn't shown in full, since it could repeat a part of the request.
func authErrText(err *auth.Error) string {
	parts := []string{"login failed"}
	if err.Response != nil {
		parts = append(parts, fmt.Sprintf("HTTP %d", err.Response.StatusCode))
	}
	var body struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if json.Unmarshal(err.Body, &body) == nil {
		parts = append(parts, body.Error, body.Description)
	}
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), ": ")
}

// httpCode returns the HTTP status of err, or 0 if err isn't an HTTP error.
func httpCode(err error) int {
	var httpErr *googleapi.Error
	if errors.As(err, &httpErr) {
		return httpErr.Code
	}
	return 0
}

// isPermanent returns true if the request that returned err would fail again:
// the server refused it, or the login failed.
func isPermanent(err error) bool {
	var httpErr *googleapi.Error
	if !errors.As(err, &httpErr) {
		return errz.Has[*auth.Error](err)
	}
	switch httpErr.Code {
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return false
	case http.StatusForbidden:
		return len(httpErr.Errors) == 0 || httpErr.Errors[0].Reason != reasonRateLimit
	default:
		return httpErr.Code/100 == 4
	}
}

// outcomeError is the error of a job, with what it says about the job's rows.
type outcomeError struct {
	error
	Class driver.ExecErrClass
}

// Unwrap returns the job's error.
func (e *outcomeError) Unwrap() error { return e.error }

// newOutcomeError returns err as an outcomeError.
func newOutcomeError(class driver.ExecErrClass, err error) error {
	return errz.Err(&outcomeError{error: errw(err), Class: class}, errz.Skip(1))
}

// classifyExecErr is the driver.ExecErrClassifier. Only runJob knows whether a
// job wrote anything, so the class of a submitted statement's error is that of
// its outcomeError. In particular, a bare 4xx says nothing about the job.
func classifyExecErr(err error, submitted bool) driver.ExecErrClass {
	if !submitted {
		return driver.ExecErrLocal
	}
	var outcome *outcomeError
	if errors.As(err, &outcome) {
		return outcome.Class
	}
	return driver.ExecErrUnconfirmed
}
