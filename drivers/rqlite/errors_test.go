package rqlite

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/rqlite/gorqlite"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/sqlite3/sl3shared"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

func newTestSrc(t *testing.T) *source.Source {
	t.Helper()
	return &source.Source{
		Handle:   "@rq",
		Location: location.Parse(drivertype.Rqlite, "rqlite://host:4001"),
	}
}

func TestClassifyExecErr(t *testing.T) {
	stmtErr := errw(gorqlite.StatementErrors{errors.New(`unknown database "nope"`)})
	unconfirmed := errz.Err(&unconfirmedWriteError{cause: context.DeadlineExceeded, host: "host:4001"})
	testCases := []struct {
		name      string
		err       error
		submitted bool
		want      driver.ExecErrClass
	}{
		{"temp_table", errz.Wrap(sl3shared.CheckCreateTable("temp", "t"), "rqlite"), true, driver.ExecErrLocal},
		{"statement_error", errz.Wrap(stmtErr, "wrap"), true, driver.ExecErrRejected},
		{"missing_table", errw(gorqlite.StatementErrors{errors.New("no such table: t")}), true, driver.ExecErrRejected},
		{"unconfirmed", errw(unconfirmed), true, driver.ExecErrUnconfirmed},
		{"other", errw(errors.New("EOF")), true, driver.ExecErrUnconfirmed},
		{"canceled", errw(context.Canceled), true, driver.ExecErrUnconfirmed},
		{"not_submitted", errw(errors.New("EOF")), false, driver.ExecErrLocal},
	}
	// The driver of an open source is the one that's used.
	classify := driver.ExecErrClassifierFor(&enrichingSQLDriver{driveri: &driveri{}, src: newTestSrc(t)})
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, tc.err)
			require.Equal(t, tc.want, classify(tc.err, tc.submitted))
		})
	}
}

func TestIsTLSSignal(t *testing.T) {
	testCases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"random error", errz.New("boom"), false},
		{"tls record header error", tls.RecordHeaderError{Msg: "x"}, true},
		{"tls record header error wrapped", errz.Wrap(tls.RecordHeaderError{Msg: "x"}, "wrap"), true},
		{"io.EOF direct", io.EOF, true},
		{"io.EOF wrapped", errz.Wrap(io.EOF, "wrap"), true},
		{
			"canonical 400 body substring",
			errz.New("Bad Request: Client sent an HTTP request to an HTTPS server"), true,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, isTLSSignal(tc.err))
		})
	}
}

func TestRewriteTLSSignalError(t *testing.T) {
	src := newTestSrc(t)

	t.Run("nil passes through", func(t *testing.T) {
		require.NoError(t, rewriteTLSSignalError(nil, src))
	})

	t.Run("non-tls error passes through unchanged", func(t *testing.T) {
		in := errz.New("dns lookup failed")
		out := rewriteTLSSignalError(in, src)
		// Verify the exact same error pointer is returned, not just an equal
		// message. A re-wrap would produce a distinct *errz with a different
		// stack, so the pointers would differ.
		require.Same(t, in, out)
	})

	t.Run("tls signal error gets the actionable hint", func(t *testing.T) {
		in := io.EOF
		out := rewriteTLSSignalError(in, src)
		require.Error(t, out)
		require.Contains(t, out.Error(), "appears to require TLS")
		require.Contains(t, out.Error(), "?tls=true")
		require.Contains(t, out.Error(), "&insecure=true")
		require.Contains(t, out.Error(), "@rq")

		// The human form is the concise one-liner; the retry remedy
		// stays in the long form.
		var hr errz.HumanReadable
		require.True(t, errors.As(out, &hr))
		require.Equal(t,
			"@rq: rqlite: TLS required: endpoint serves HTTPS, but source uses HTTP",
			hr.HumanError())
	})

	t.Run("tls signal hint preserves existing query params", func(t *testing.T) {
		src := &source.Source{
			Handle:   "@rq",
			Location: location.Parse(drivertype.Rqlite, "rqlite://host:4001?level=strong"),
		}
		out := rewriteTLSSignalError(io.EOF, src)
		require.Error(t, out)
		require.Contains(t, out.Error(), "tls=true")
		require.Contains(t, out.Error(), "level=strong")
		require.NotContains(t, out.Error(), "?level=strong?tls=true",
			"must not produce malformed double-question-mark URL")
	})

	t.Run("does not rewrite when tls=true already set", func(t *testing.T) {
		src := &source.Source{
			Handle:   "@rq",
			Location: location.Parse(drivertype.Rqlite, "rqlite://host:4001?tls=true"),
		}
		out := rewriteTLSSignalError(io.EOF, src)
		// Should pass through unchanged (same pointer / same message).
		require.Same(t, io.EOF, out)
	})
}

func TestRewritePlainHTTPSignalError(t *testing.T) {
	srcTLS := &source.Source{
		Handle:   "@rq",
		Location: location.Parse(drivertype.Rqlite, "rqlite://host:4001?tls=true"),
	}
	gorqliteErr := errz.New("tried all peers unsuccessfully. here are the results:\n" +
		`   peer #0: https://host:4001/db/query failed due to ` +
		`Get "https://host:4001/db/query": ` +
		"http: server gave HTTP response to HTTPS client")

	t.Run("nil passes through", func(t *testing.T) {
		require.NoError(t, rewritePlainHTTPSignalError(nil, srcTLS))
	})

	t.Run("unrelated error passes through unchanged", func(t *testing.T) {
		in := errz.New("connection refused")
		require.Same(t, in, rewritePlainHTTPSignalError(in, srcTLS))
	})

	t.Run("signal without tls=true passes through", func(t *testing.T) {
		src := newTestSrc(t) // no tls param
		require.Same(t, gorqliteErr, rewritePlainHTTPSignalError(gorqliteErr, src))
	})

	t.Run("signal with unparseable location passes through", func(t *testing.T) {
		src := &source.Source{
			Handle:   "@rq",
			Location: location.Parse(drivertype.Rqlite, "rqlite://%zz"),
		}
		require.Same(t, gorqliteErr, rewritePlainHTTPSignalError(gorqliteErr, src))
	})

	t.Run("signal with tls=true gets mismatch message", func(t *testing.T) {
		out := rewritePlainHTTPSignalError(gorqliteErr, srcTLS)
		require.Error(t, out)
		require.Contains(t, out.Error(), "endpoint serves plain HTTP")
		require.Contains(t, out.Error(), "remove tls=true")
		require.Contains(t, out.Error(), "server gave HTTP response to HTTPS client")

		var hr errz.HumanReadable
		require.True(t, errors.As(out, &hr))
		require.Equal(t,
			"@rq: rqlite: TLS mismatch: endpoint serves HTTP, but source uses HTTPS",
			hr.HumanError())
	})

	t.Run("enrichConnError routes the signal here", func(t *testing.T) {
		out := enrichConnError(gorqliteErr, srcTLS)
		var hr errz.HumanReadable
		require.True(t, errors.As(out, &hr))
		require.Contains(t, hr.HumanError(), "TLS mismatch")
	})
}

func TestIsCertVerificationError(t *testing.T) {
	testCases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"random error", errz.New("boom"), false},
		{"x509.UnknownAuthorityError", x509.UnknownAuthorityError{}, true},
		{"x509.UnknownAuthorityError wrapped", errz.Wrap(x509.UnknownAuthorityError{}, "wrap"), true},
		// x509.HostnameError is emitted by stdlib as a value, but its Error()
		// method dereferences Certificate. Using errz.Wrap on a zero-value
		// pointer fails; we test the type-match by wrapping a substring that
		// the substring-fallback would also catch.
		{
			"x509: hostname error substring",
			errz.New("x509: certificate is valid for example.com, not host"), true,
		},
		// x509.CertificateInvalidError has no direct errors.As check in
		// isCertVerificationError: its Reason set includes Expired, where
		// the correct action is "renew the cert", not "add ?insecure=true".
		// However, its Error() string begins with "x509:" so the substring
		// fallback still catches it and returns true. That is a known
		// limitation of the substring-fallback path, which fires only when
		// gorqlite has already serialized the error to a string in
		// production.
		{
			"x509.CertificateInvalidError caught by substring fallback",
			x509.CertificateInvalidError{Reason: x509.Expired},
			true,
		},
		{
			"tls.CertificateVerificationError",
			&tls.CertificateVerificationError{Err: errz.New("verify")}, true,
		},
		{
			"x509: substring in serialized message",
			errz.New("rqliteApiCall: x509: certificate signed by unknown authority"), true,
		},
		{
			"tls.RecordHeaderError is not a cert error",
			tls.RecordHeaderError{Msg: "bad"},
			false,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, isCertVerificationError(tc.err))
		})
	}
}

func TestRewriteCertVerificationError(t *testing.T) {
	src := newTestSrc(t)

	t.Run("nil passes through", func(t *testing.T) {
		require.NoError(t, rewriteCertVerificationError(nil, src))
	})

	t.Run("non-cert error passes through unchanged", func(t *testing.T) {
		in := errz.New("connection refused")
		out := rewriteCertVerificationError(in, src)
		require.Same(t, in, out)
	})

	t.Run("cert error gets the actionable hint", func(t *testing.T) {
		in := x509.UnknownAuthorityError{}
		out := rewriteCertVerificationError(in, src)
		require.Error(t, out)
		require.Contains(t, out.Error(), "certificate verification failed")
		require.Contains(t, out.Error(), "tls=true")
		require.Contains(t, out.Error(), "insecure=true")
		require.Contains(t, out.Error(), "@rq")

		// The human form is the concise one-liner; the retry remedy
		// stays in the long form.
		var hr errz.HumanReadable
		require.True(t, errors.As(out, &hr))
		require.Equal(t, "@rq: rqlite: TLS cert verification failed",
			hr.HumanError())
	})

	t.Run("cert error hint uses & when location already has ?", func(t *testing.T) {
		srcTLS := &source.Source{
			Handle:   "@rq",
			Location: location.Parse(drivertype.Rqlite, "rqlite://host:4001?tls=true"),
		}
		in := x509.UnknownAuthorityError{}
		out := rewriteCertVerificationError(in, srcTLS)
		require.Error(t, out)
		// suggestLocWithParams merges via url.Values; keys sort alphabetically.
		require.Contains(t, out.Error(), "insecure=true")
		require.Contains(t, out.Error(), "tls=true")
		// Verify we did NOT produce the malformed "?tls=true?tls=true" form.
		require.NotContains(t, out.Error(), "?tls=true?tls=true")
		// Verify tls=true is not duplicated in the URL.
		require.NotContains(t, out.Error(), "tls=true&tls=true")
	})

	t.Run("cert error hint includes tls=true even when location has unrelated query", func(t *testing.T) {
		src := &source.Source{
			Handle:   "@rq",
			Location: location.Parse(drivertype.Rqlite, "rqlite://host:4001?level=strong"),
		}
		in := x509.UnknownAuthorityError{}
		out := rewriteCertVerificationError(in, src)
		require.Error(t, out)
		require.Contains(t, out.Error(), "tls=true")
		require.Contains(t, out.Error(), "insecure=true")
		require.Contains(t, out.Error(), "level=strong")
	})
}

// TestPing_PlainHTTPAgainstTLSServer_GetsTLSHint exercises the real
// error path: a plain-HTTP request to a TLS listener gets Go's
// canonical 400 response ("Client sent an HTTP request to an HTTPS
// server"), gorqlite serializes it into its failure-log string, and
// Ping's enrichConnError must rewrite it with the ?tls=true hint.
// This pins both the call-site wiring (Ping -> enrichConnError) and
// the production shape of the substring classifier.
func TestPing_PlainHTTPAgainstTLSServer_GetsTLSHint(t *testing.T) {
	var host string
	server := httptest.NewTLSServer(newRqliteMockHandler(&host))
	t.Cleanup(server.Close)
	host = server.Listener.Addr().String()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	d := &driveri{}
	src := &source.Source{
		Handle:   "@rq",
		Location: location.Parse(drivertype.Rqlite, "rqlite://"+host), // Plain HTTP at a TLS port.
	}
	err := d.Ping(ctx, src, driver.ModeReadWrite)
	require.Error(t, err)
	require.Contains(t, err.Error(), "appears to require TLS")
	require.Contains(t, err.Error(), "tls=true")
}

func TestEnrichConnError(t *testing.T) {
	src := newTestSrc(t)

	t.Run("nil", func(t *testing.T) {
		require.NoError(t, enrichConnError(nil, src))
	})

	t.Run("plain unwrappable error returned unchanged", func(t *testing.T) {
		in := errz.New("unrelated boom")
		out := enrichConnError(in, src)
		require.Equal(t, in.Error(), out.Error())
	})

	t.Run("tls signal wins for an io.EOF", func(t *testing.T) {
		out := enrichConnError(io.EOF, src)
		require.Contains(t, out.Error(), "appears to require TLS")
	})

	t.Run("cert error gets the cert hint", func(t *testing.T) {
		out := enrichConnError(x509.UnknownAuthorityError{}, src)
		require.Contains(t, out.Error(), "certificate verification failed")
	})
}
