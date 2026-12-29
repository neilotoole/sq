package cassandra

import (
	"testing"
	"time"

	gocql "github.com/apache/cassandra-gocql-driver/v2"
	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
	"github.com/neilotoole/sq/testh/tu"
)

func TestClusterConfig(t *testing.T) {
	cfg, err := clusterConfig("cassandra://alice:p%40ss@h1,h2:9999/ks?consistency=one&page_size=10&timeout=5s", "")
	require.NoError(t, err)
	// A host without a port has the port of the next host that has one.
	require.Equal(t, []string{"h1:9999", "h2:9999"}, cfg.Hosts)
	require.Equal(t, gocql.PasswordAuthenticator{Username: "alice", Password: "p@ss"}, cfg.Authenticator)
	require.Equal(t, "ks", cfg.Keyspace)
	require.Equal(t, gocql.One, cfg.Consistency)
	require.Equal(t, 10, cfg.PageSize)
	require.Equal(t, 5*time.Second, cfg.Timeout)
	require.Nil(t, cfg.SslOpts)

	cfg, err = clusterConfig("cassandra://localhost?tls=true&tls_ca=a@b.pem&tls_cert=c.pem&tls_key=k.pem", "other")
	require.NoError(t, err)
	require.Equal(t, []string{"localhost:9042"}, cfg.Hosts)
	require.Nil(t, cfg.Authenticator)
	require.Equal(t, "other", cfg.Keyspace, "the schema override replaces the location's keyspace")
	require.Equal(t, gocql.LocalQuorum, cfg.Consistency)
	require.True(t, cfg.SslOpts.EnableHostVerification)
	require.Equal(t, "a@b.pem", cfg.SslOpts.CaPath)

	cfg, err = clusterConfig("cassandra://[::1]/alternator_my-tbl.v2?tls=true&tls_skip_verify=true", "")
	require.NoError(t, err)
	require.Equal(t, "alternator_my-tbl.v2", cfg.Keyspace, "ScyllaDB allows such a name")
	require.Equal(t, []string{"[::1]:9042"}, cfg.Hosts)
	require.False(t, cfg.SslOpts.EnableHostVerification)
}

func TestClusterConfig_errors(t *testing.T) {
	testCases := []struct {
		loc     string
		wantErr string
	}{
		{loc: "postgres://u:s3cret@h/ks", wantErr: "scheme must be {cassandra}"},
		{loc: "cassandra://u:s3cret@/ks", wantErr: "missing host"},
		{loc: "cassandra://u:s3cret@h1,,h2/ks", wantErr: "missing host"},
		{loc: "cassandra://u:s3cret@h1:port,h2:9042/ks", wantErr: "invalid port"},
		{loc: "cassandra://u:s3cret@h:99999/ks", wantErr: "invalid port"},
		{loc: "cassandra://u:s3cret@h:port/ks", wantErr: "malformed URL"},
		{loc: "cassandra://u:s3cret?@h/ks", wantErr: "malformed URL"},
		// An unescaped character ends the password early, and what follows looks like
		// a host, a keyspace, a param or a fragment.
		{loc: "cassandra://u:123/s3cret@h/ks", wantErr: "malformed URL"},
		{loc: "cassandra://u:123/s3cret@h", wantErr: "malformed URL"},
		{loc: "cassandra://u:123?s3cret@h/ks", wantErr: "malformed URL"},
		{loc: "cassandra://u:123/s3cret#b@h/ks", wantErr: "malformed URL"},
		{loc: "cassandra://u:a@s3cret#b@h/ks", wantErr: "malformed URL"},
		{loc: "cassandra://u:s3cret@h/ks/tbl", wantErr: "invalid keyspace {ks/tbl}"},
		{loc: "cassandra://u:s3cret@h/my ks", wantErr: "invalid keyspace {my ks}"},
		{loc: "cassandra://u:s3cret@h/ks?consistency=most", wantErr: "param {consistency}"},
		// That's for conditional writes. sq's inserts would fail.
		{loc: "cassandra://u:s3cret@h/ks?consistency=SERIAL", wantErr: "unknown consistency {SERIAL}"},
		{loc: "cassandra://u:s3cret@h/ks?page_size=0", wantErr: "param {page_size}: must be at least 1"},
		{loc: "cassandra://u:s3cret@h/ks?timeout=-1s", wantErr: "param {timeout}: must not be negative"},
		{loc: "cassandra://u:s3cret@h/ks?consistancy=ONE", wantErr: "unknown param {consistancy}"},
		// Without tls=true, the connection would silently not be encrypted.
		{loc: "cassandra://u:s3cret@h/ks?tls_ca=ca.pem", wantErr: "param {tls_ca} requires {tls=true}"},
		{loc: "cassandra://u:s3cret@h/ks?tls=true&tls_cert=c.pem", wantErr: "require each other"},
	}
	for i, tc := range testCases {
		t.Run(tu.Name(i, tc.wantErr), func(t *testing.T) {
			_, err := clusterConfig(tc.loc, "")
			require.ErrorContains(t, err, tc.wantErr)
			require.NotContains(t, err.Error(), "s3cret")
		})
	}
}

// TestConnParams_Classified checks that sq knows whether the value of each param
// that it suggests can be shown.
func TestConnParams_Classified(t *testing.T) {
	for key := range (&driveri{}).ConnParams() {
		require.NotEqual(t, location.ParamUnlisted, location.ClassifyParam(drivertype.Cassandra, key), key)
	}
}
