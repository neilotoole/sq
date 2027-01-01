package bigquery

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"cloud.google.com/go/auth"
	"cloud.google.com/go/bigquery"
	"google.golang.org/api/googleapi"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
)

// The reasons that BigQuery gives for some errors.
const (
	reasonNotFound     = "notFound"
	reasonAccessDenied = "accessDenied"
	reasonInvalid      = "invalid"
	reasonInvalidQuery = "invalidQuery"
	reasonBytesLimit   = "bytesBilledLimitExceeded"
	reasonStopped      = "stopped"
	reasonRateLimit    = "rateLimitExceeded"
	reasonJobRateLimit = "jobRateLimitExceeded"
	reasonBackend      = "backendError"
)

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
		return requestErr(err, urlErr)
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

// Unwrap returns the error from Google's client, or nil if that isn't kept.
func (e *apiError) Unwrap() error { return e.err }

// newAPIError returns err with BigQuery's reason and message. Any encoded names
// in the message are decoded.
func newAPIError(err error, reason, msg string) error {
	msg = decodeQuotedNames(msg)
	if reason == reasonBytesLimit {
		if m := bytesLimitRe.FindStringSubmatch(msg); m != nil {
			msg = fmt.Sprintf("the query needs %s bytes, which is over the limit of %s bytes billed", m[2], m[1])
		}
		msg += " (" + OptMaxBytesBilled.Key() + ")"
	}

	err = &apiError{err: err, msg: msg}
	if reason == reasonNotFound {
		return driver.NewNotExistError(err, "")
	}
	return errz.Err(err, errz.Skip(1))
}

// requestErr is errw for a request that got no response from BigQuery. The
// urlErr in err has the reason. Its URL isn't shown, since an upload's URL lets
// anyone who has it write to the upload.
func requestErr(err error, urlErr *url.Error) error {
	if errz.Stacks(urlErr.Err) != nil {
		// It's from sq, which supplies the body of an upload.
		return newAPIError(err, "", "request failed: "+urlErr.Err.Error())
	}
	if isLoginTimeout(urlErr.Err) {
		return newAPIError(err, "", "login failed: no answer")
	}
	if cause := safeCause(urlErr.Err); cause != nil {
		return newAPIError(err, "", "request failed: "+cause.Error())
	}

	// What's left is probably a failed login of a kind that has no error type.
	// The text can include the token, so neither the text nor the error is kept.
	if !loginErrRe.MatchString(urlErr.Err.Error()) {
		return newAPIError(contextErr(err), "", "request failed")
	}
	var (
		code int
		body string
	)
	if m := loginStatusRe.FindStringSubmatch(urlErr.Err.Error()); m != nil {
		code, _ = strconv.Atoi(m[1])
		body = m[2]
	}
	return newAPIError(contextErr(err), "", loginErrText(code, []byte(body)))
}

// loginErrRe matches the text of an error from Google's login library, which
// starts with the name of one of its packages.
var loginErrRe = regexp.MustCompile(
	`^(?:auth|cert|credentials|downscope|externalaccount|httptransport|idtoken|impersonate|jwt|regionalaccessboundary): `,
)

// loginStatusRe matches the text of a login server's refusal, if its error has
// no type.
var loginStatusRe = regexp.MustCompile(`(?s)^(?:[a-z ]+: )*status code (\d{3}): (.*)$`)

// loginSetupErr returns the error of a failure to create Google's client, err.
// That makes no request, so the login's configuration is at fault. The text
// isn't shown, since it could quote the credentials.
func loginSetupErr(err error) error {
	if cause := safeCause(err); cause != nil {
		return newAPIError(cause, "", cause.Error())
	}
	return newAPIError(contextErr(err), "", "the login can't be used")
}

// contextErr returns the context's error if err is due to a context, or else
// nil.
func contextErr(err error) error {
	for _, ctxErr := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, ctxErr) {
			return ctxErr
		}
	}
	return nil
}

// safeCause returns the error within err that's a failure of the network or of
// reading a file, or that's a context's. Such an error's text has no
// credentials, although the text of an error that wraps it may. If there's
// none, safeCause returns nil.
func safeCause(err error) error {
	for {
		// A URL can have secrets.
		var urlErr *url.Error
		if !errors.As(err, &urlErr) {
			break
		}
		err = urlErr.Err
	}

	var (
		pathErr *fs.PathError
		netErr  net.Error
		tlsErr  *tls.CertificateVerificationError
	)
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.As(err, &pathErr):
		return pathErr
	case errors.As(err, &netErr):
		return netErr
	case errors.As(err, &tlsErr):
		return tlsErr
	case errors.Is(err, io.ErrUnexpectedEOF):
		return io.ErrUnexpectedEOF
	case errors.Is(err, io.EOF):
		return io.EOF
	}
	if err == nil || !networkErrRe.MatchString(err.Error()) && statusOfText(err.Error()) == 0 {
		return nil
	}
	if before, _, ok := strings.Cut(err.Error(), "malformed"); ok {
		// The rest quotes the response, which could be a login server's.
		return errors.New(before + "malformed response")
	}
	return err
}

// networkErrRe matches the text of the errors of net/http and its HTTP/2
// package that have no exported type. A login error starts with another word.
var networkErrRe = regexp.MustCompile(`^(?:http|http2|net/http|stream error|connection error): `)

// statusOfText returns the HTTP error status whose standard text is s, or 0 if there's none.
// That's the whole text of net/http's error if a proxy refuses to connect.
func statusOfText(s string) int {
	for code := http.StatusBadRequest; code <= http.StatusNetworkAuthenticationRequired; code++ {
		if s != "" && s == http.StatusText(code) {
			return code
		}
	}
	return 0
}

// authErrText returns the text of err, a login server's refusal.
func authErrText(err *auth.Error) string {
	code := 0
	if err.Response != nil {
		code = err.Response.StatusCode
	}
	return loginErrText(code, err.Body)
}

// statusRe matches a status of Google's APIs, such as PERMISSION_DENIED.
var statusRe = regexp.MustCompile(`^[A-Z_]+$`)

// loginErrText returns the text for a login server's response. The response
// isn't shown in full, since it could repeat a part of the request. The code is
// 0 if there was no response.
//
// The response's error is a word, or, from Google's APIs, an object whose
// status is one.
func loginErrText(code int, respBody []byte) string {
	parts := []string{"login failed"}
	if code != 0 {
		parts = append(parts, fmt.Sprintf("HTTP %d", code))
	}
	var body struct {
		Description string          `json:"error_description"`
		Error       json.RawMessage `json:"error"`
	}
	if json.Unmarshal(respBody, &body) == nil {
		var word string
		var apiErr struct {
			Status string `json:"status"`
		}
		if json.Unmarshal(body.Error, &word) != nil && json.Unmarshal(body.Error, &apiErr) == nil &&
			statusRe.MatchString(apiErr.Status) {
			word = apiErr.Status
		}
		parts = append(parts, word, body.Description)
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

// httpReason returns the reason that BigQuery gives for err, or an empty string
// if err isn't an HTTP error, or has no reason.
func httpReason(err error) string {
	var httpErr *googleapi.Error
	if errors.As(err, &httpErr) && len(httpErr.Errors) > 0 {
		return httpErr.Errors[0].Reason
	}
	return ""
}

// queryErrInfo returns the reason and message that BigQuery gives for err, the
// error of a query, or empty strings if err isn't from BigQuery.
func queryErrInfo(err error) (reason, msg string) {
	var (
		httpErr *googleapi.Error
		jobErr  *bigquery.Error
	)
	switch {
	case errors.As(err, &httpErr):
		return httpReason(err), httpErr.Message
	case errors.As(err, &jobErr):
		return jobErr.Reason, jobErr.Message
	default:
		return "", ""
	}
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

// isRetryable returns true if a read that returned err may succeed if it's
// tried again. It covers what Google's client retries.
func isRetryable(err error) bool {
	var httpErr *googleapi.Error
	if errors.As(err, &httpErr) {
		if len(httpErr.Errors) > 0 && slices.Contains([]string{reasonBackend, reasonRateLimit}, httpErr.Errors[0].Reason) {
			return true
		}
		return slices.Contains([]int{
			http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout,
		}, httpErr.Code)
	}
	if !isNetworkErr(err) || errz.Has[*tls.CertificateVerificationError](err) {
		return false
	}
	switch code := statusOfText(safeCause(err).Error()); code {
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return true
	default:
		// If a proxy refuses to connect, such as because it needs a login, it will again.
		return code/100 != 4
	}
}

// isNetworkErr returns true if the request that returned err got no response because of the
// network, such as a dropped connection. An earlier request may have been answered.
func isNetworkErr(err error) bool {
	return httpCode(err) == 0 && !isContextErr(err) && !errz.Has[*auth.Error](err) &&
		!errz.Has[*fs.PathError](err) && safeCause(err) != nil
}

// isContextErr returns true if err is a context's error, or wraps one. Unlike errz.IsErrContext,
// it returns false for the errors that only match context.DeadlineExceeded: that of a connection
// that timed out, from package net, and that of an http.Client with a time limit.
func isContextErr(err error) bool {
	err = rootCause(err)
	return err == context.Canceled || err == context.DeadlineExceeded //nolint:errorlint // See above.
}

// isLoginTimeout returns true if err is due to a login server that didn't answer. To sign in,
// Google's library uses an http.Client with a time limit, whose error has no exported type. The
// client for BigQuery's own requests has no such limit.
func isLoginTimeout(err error) bool {
	return errors.Is(rootCause(err), context.DeadlineExceeded) && !isContextErr(err) && !errz.Has[*net.OpError](err)
}

// rootCause returns the innermost error that err wraps. Google's client can return a context's
// error together with that of the last try. It unwraps to the latter, so that's the one that
// counts.
func rootCause(err error) error {
	for next := errors.Unwrap(err); next != nil; next = errors.Unwrap(err) {
		err = next
	}
	return err
}

// outcomeError is the error of a job, with what it says about the job's rows.
type outcomeError struct {
	error
	Class driver.ExecErrClass
}

// Unwrap returns the job's error.
func (e *outcomeError) Unwrap() error { return e.error }

// newOutcomeError returns err as an outcomeError. If err is a cancellation, and the
// class is ExecErrUnconfirmed, the error is a driver.CanceledWriteError too.
func newOutcomeError(class driver.ExecErrClass, err error) error {
	if class == driver.ExecErrUnconfirmed && errors.Is(err, context.Canceled) {
		err = driver.NewCanceledWriteError(err)
	}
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
