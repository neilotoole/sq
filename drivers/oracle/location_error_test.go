package oracle_test

import (
	"context"
	"encoding/asn1"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/drivers/oracle"
	"github.com/neilotoole/sq/libsq/core/secret"
	"github.com/neilotoole/sq/libsq/driver"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/loccorpus"
	"github.com/neilotoole/sq/testh/tu"
)

// TestLocationErrors checks the error for a location that the library can't parse. If the library
// did parse one, it would connect to 127.0.0.1:1, which is closed. The locations that it would read
// another way are in TestConnInput_Errors, which doesn't connect.
func TestLocationErrors(t *testing.T) {
	const prefix = "source @h: invalid oracle location"
	const base = "oracle://a:pw@127.0.0.1:1/d"
	testCases := []loccorpus.ErrorCase{
		{Location: base + "?foo=hunter2", Want: prefix + ": invalid param {foo}"},
		{Location: base + "?SERVER%20LOCATION=hunter2", Want: prefix + ": invalid param {SERVER%20LOCATION}"},
		{Location: base + "?wallet=/nonexistent/hunter2", Want: prefix + ": invalid param {wallet}: "},
		{Location: "oracle://a:hunter2@127.0.0.1:1", Want: prefix + ": empty SID and service name"},
		{Location: "oracle://a:hunter2@127.0.0.1:1/", Want: prefix + ": empty SID and service name"},
		{
			Location: "oracle://a:hunter2@127.0.0.1:1/?wallet=/hunter2",
			Want:     prefix + ": you should specify server/service if you will use wallet",
		},
		{Location: base + "?TIMEOUT=hunter2", Want: prefix + ": TIMEOUT value must be an integer"},
		{Location: base + "?CONNECTION%20TIMEOUT=hunter2", Want: prefix + ": TIMEOUT value must be an integer"},
		{
			Location: base + "?LOB%20FETCH=hunter2",
			Want:     prefix + ": LOB FETCH value should be either INLINE/PRE (default) or STREAM/POST",
		},
		{
			Location: base + "?FAILOVER=hunter2",
			Want: prefix + ": starting from v2.7.0 this feature (FAILOVER) is not supported and the driver " +
				"use database/sql package fail over",
		},
		{
			Location: base + "?RETRY%20TIME=hunter2",
			Want: prefix + ": starting from v2.7.0 this feature (RETRY TIME) is not supported and the driver " +
				"use database/sql package fail over",
		},
		{Location: base + "?connStr=hunter2", Want: prefix + ": no address passed in connection string"},
	}

	// go-ora reads cwallet.sso without a password, and ewallet.p12 with one.
	wallet := func(name string, data []byte) string {
		dir := tu.TempDir(t)
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), data, 0o600))
		return base + "?wallet%20password=hunter2&wallet=" + url.QueryEscape(dir)
	}
	header := func(version, kind byte) []byte {
		return []byte{161, 248, 78, 54, 0, 0, 0, version, 0, 0, 0, 0, kind}
	}
	testCases = append(testCases,
		loccorpus.ErrorCase{
			Location: wallet("cwallet.sso", []byte("x")), Want: prefix + ": wallet data too small",
		},
		loccorpus.ErrorCase{
			Location: wallet("cwallet.sso", make([]byte, 13)), Want: prefix + ": TCPS: Invalid SSL Wallet (Magic)",
		},
		loccorpus.ErrorCase{
			Location: wallet("cwallet.sso", header(1, 0)), Want: prefix + ": invalid Wallet header version",
		},
		loccorpus.ErrorCase{
			Location: wallet("cwallet.sso", header(6, 0)), Want: prefix + ": invalid Wallet header",
		},
		loccorpus.ErrorCase{
			Location: wallet("ewallet.p12", rc2Wallet(t)), Want: prefix + ": RC2 Wallet decryption is not supported",
		},
	)

	drvr, err := (&oracle.Provider{Log: slog.New(slog.DiscardHandler)}).DriverFor(drivertype.Oracle)
	require.NoError(t, err)
	open := func(t *testing.T, ctx context.Context, src *source.Source) error {
		t.Helper()
		_, openErr := drvr.Open(ctx, src, driver.ModeReadOnly)
		pingErr := drvr.Ping(ctx, src, driver.ModeReadOnly)
		require.EqualError(t, pingErr, openErr.Error())
		return openErr
	}
	loccorpus.CheckErrors(t, drivertype.Oracle, testCases, open)
}

// TestScrubber checks that the driver registers the passwords that its library reads.
func TestScrubber(t *testing.T) {
	scrubber := &secret.Scrubber{}
	drvr, err := (&oracle.Provider{Log: slog.New(slog.DiscardHandler), Scrubber: scrubber}).
		DriverFor(drivertype.Oracle)
	require.NoError(t, err)

	src := &source.Source{Handle: "@h", Location: location.ParseLiteral(drivertype.Oracle,
		"oracle://alice:hunter2@127.0.0.1:1/sakila?OS%20PASSWORD=hunter3")}
	require.Error(t, drvr.Ping(t.Context(), src, driver.ModeReadOnly)) // The port is closed.

	names := "oracle alice 127.0.0.1 sakila"
	require.Equal(t, names+": xxxxx, xxxxx", scrubber.Scrub(names+": hunter2, hunter3"))
}

// rc2Wallet returns a PKCS #12 file whose content is said to be encrypted with RC2.
func rc2Wallet(t *testing.T) []byte {
	t.Helper()
	marshal := func(v any) []byte {
		data, err := asn1.Marshal(v)
		require.NoError(t, err)
		return data
	}
	explicit := func(data []byte) asn1.RawValue {
		return asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: data}
	}
	type contentInfo struct {
		Type    asn1.ObjectIdentifier
		Content asn1.RawValue
	}
	type algorithm struct{ Algorithm asn1.ObjectIdentifier }
	type encryptedContent struct {
		Type      asn1.ObjectIdentifier
		Algorithm algorithm
	}
	type encryptedData struct {
		Version int
		Content encryptedContent
	}
	type pfx struct {
		Version  int
		AuthSafe contentInfo
	}

	oidData := asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidEncrypted := asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 6}
	oidRC2 := asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 6}
	content := encryptedData{Content: encryptedContent{Type: oidData, Algorithm: algorithm{oidRC2}}}
	safe := []contentInfo{{Type: oidEncrypted, Content: explicit(marshal(content))}}
	return marshal(pfx{Version: 3, AuthSafe: contentInfo{Type: oidData, Content: explicit(marshal(marshal(safe)))}})
}
