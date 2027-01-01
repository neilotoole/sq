package databricks

import (
	"context"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/options"
	"github.com/neilotoole/sq/libsq/source"
	"github.com/neilotoole/sq/libsq/source/drivertype"
	"github.com/neilotoole/sq/libsq/source/location"
)

const (
	pat  = "dapiSECRET"
	base = "databricks://token:" + pat + "@h.cloud.databricks.com:443/sql/1.0/warehouses/abc"
)

func dsnQuery(t *testing.T, dsn string) url.Values {
	t.Helper()
	_, rawQuery, ok := strings.Cut(dsn, "?")
	require.True(t, ok)
	q, err := url.ParseQuery(rawQuery)
	require.NoError(t, err)
	return q
}

func TestBuildDSN_Defaults(t *testing.T) {
	dsn, err := buildDSN(base+"?catalog=c", "", "", nil)
	require.NoError(t, err)
	require.False(t, strings.HasPrefix(dsn, locPrefix))
	require.True(t, strings.HasPrefix(dsn, "token:"+pat+"@h.cloud.databricks.com:443/sql/1.0/warehouses/abc?"))
	q := dsnQuery(t, dsn)
	require.Equal(t, "false", q.Get("enableTelemetry"))
	require.Equal(t, "sq", q.Get("userAgentEntry"))
	require.Equal(t, "c", q.Get("catalog"))
	require.Equal(t, "true", q.Get("ansi_mode"))
	require.Len(t, q, 4)

	dsn, err = buildDSN(base+"?catalog=c&enableTelemetry=true&userAgentEntry=x", "", "", nil)
	require.NoError(t, err)
	q = dsnQuery(t, dsn)
	require.Equal(t, "true", q.Get("enableTelemetry"))
	require.Equal(t, "x", q.Get("userAgentEntry"))
}

func TestBuildDSN_Namespace(t *testing.T) {
	dsn, err := buildDSN(base+"?catalog=c&schema=s", "c2", "s2", nil)
	require.NoError(t, err)
	q := dsnQuery(t, dsn)
	require.Equal(t, "c2", q.Get("catalog"))
	require.Equal(t, "s2", q.Get("schema"))

	dsn, err = buildDSN(base+"?catalog=c&schema=s", "", "", nil)
	require.NoError(t, err)
	q = dsnQuery(t, dsn)
	require.Equal(t, "c", q.Get("catalog"))
	require.Equal(t, "s", q.Get("schema"))

	// A catalog alone, as from --src.schema=c2., means c2's default schema:
	// the location's schema s belongs to catalog c.
	dsn, err = buildDSN(base+"?catalog=c&schema=s", "c2", "", nil)
	require.NoError(t, err)
	q = dsnQuery(t, dsn)
	require.Equal(t, "c2", q.Get("catalog"))
	require.False(t, q.Has("schema"))

	// A schema alone keeps the location's catalog.
	dsn, err = buildDSN(base+"?catalog=c&schema=s", "", "s2", nil)
	require.NoError(t, err)
	q = dsnQuery(t, dsn)
	require.Equal(t, "c", q.Get("catalog"))
	require.Equal(t, "s2", q.Get("schema"))
}

func TestBuildDSN_Timezone(t *testing.T) {
	dsn, err := buildDSN(base+"?TimeZone=Asia/Tokyo", "", "", nil)
	require.NoError(t, err)
	q := dsnQuery(t, dsn)
	require.Equal(t, "Asia/Tokyo", q.Get("timezone"))
	require.False(t, q.Has("TimeZone"))

	_, err = buildDSN(base+"?timezone=UTC&TIMEZONE=UTC", "", "", nil)
	require.Error(t, err)
}

// acceptedParams is a valid value for every allowlisted key.
var acceptedParams = []string{
	"catalog=c", "schema=s", "timeout=30", "maxRows=1000", "userAgentEntry=x",
	"useCloudFetch=false", "maxDownloadThreads=4", "enableTelemetry=true",
	"telemetry_flush_interval=10s", "useArrowNativeDecimal=false",
	"enableMetricViewMetadata=true", "ansi_mode=true", "statement_timeout=60",
	"use_cached_result=false", "query_tags=a:b",
}

// TestBuildDSN_AcceptsBounds checks the bounds of the numeric parameters
// that the driver range-checks: a timeout up to the largest number of
// seconds a time.Duration holds, and a download thread count of 0, which the
// driver reads as its default.
func TestBuildDSN_AcceptsBounds(t *testing.T) {
	for _, p := range []string{"timeout=0", "timeout=9223372036", "maxDownloadThreads=0"} {
		t.Run(p, func(t *testing.T) {
			_, err := buildDSN(base+"?"+p, "", "", nil)
			require.NoError(t, err)
		})
	}
}

func TestBuildDSN_Accepts(t *testing.T) {
	for _, p := range acceptedParams {
		t.Run(p, func(t *testing.T) {
			dsn, err := buildDSN(base+"?"+p, "", "", nil)
			require.NoError(t, err)
			k, v, _ := strings.Cut(p, "=")
			require.Equal(t, v, dsnQuery(t, dsn).Get(k))
		})
	}
}

var rejectedLocations = []string{
	base + "?accessToken=SENTINEL",
	base + "?clientSecret=SENTINEL",
	base + "?clientId=SENTINEL",
	base + "?clientID=SENTINEL",
	base + "?authType=Pat",
	base + "?useKernel=true",
	base + "?warehouseId=SENTINEL",
	base + "?tokenCache=SENTINEL",
	base + "?enableGeoSpatialSupport=true",
	base + "?o=SENTINEL",
	base + "?Catalog=c",
	base + "?foo=SENTINEL",
	base + "?schema=",
	base + "?catalog=a&catalog=b",
	base + "?SENTINEL",
	base + "?ansi_mode=SENTINEL",
	base + "?maxRows=SENTINEL",
	base + "?useCloudFetch=SENTINEL",
	base + "?telemetry_flush_interval=SENTINEL",
	base + "?timezone=SENTINEL",
	base + "?TimeZone=SENTINEL/Zone",
	base + "?timeout=9223372037",
	base + "?timeout=-1",
	base + "?maxDownloadThreads=-1",
	"databricks://token:" + pat + "@h.cloud.databricks.com/sql/1.0/warehouses/abc",
	"databricks://token:" + pat + "@h.cloud.databricks.com:/sql/1.0/warehouses/abc",
	"databricks://token:" + pat + "@h.cloud.databricks.com:99999999999999999999/sql/1.0/warehouses/abc",
	"databricks://h.cloud.databricks.com:443/sql/1.0/warehouses/abc?catalog=c",
	"databricks://bob:" + pat + "@h.cloud.databricks.com:443/sql/1.0/warehouses/abc",
	"databricks://bob:@h.cloud.databricks.com:443/sql/1.0/warehouses/abc",
	"databricks://token:@h.cloud.databricks.com:443/sql/1.0/warehouses/abc",
	"databricks://token@h.cloud.databricks.com:443/sql/1.0/warehouses/abc",
}

func TestBuildDSN_Rejects(t *testing.T) {
	for _, loc := range rejectedLocations {
		t.Run(loc, func(t *testing.T) {
			_, err := buildDSN(loc, "", "", nil)
			require.Error(t, err)
			require.Error(t, validateLocation(loc))
		})
	}

	for _, k := range []string{"authType", "clientId", "clientID", "clientSecret", "accessToken"} {
		_, err := buildDSN(base+"?"+k+"=SENTINEL", "", "", nil)
		require.ErrorContains(t, err, "only personal access token (PAT) authentication is supported")
	}
}

func TestBuildDSN_NoEcho(t *testing.T) {
	for _, loc := range rejectedLocations {
		_, err := buildDSN(loc, "", "", nil)
		require.Error(t, err)
		require.NotContains(t, err.Error(), "SENTINEL")
		require.NotContains(t, err.Error(), pat)
		require.NotContains(t, err.Error(), "dapi")
	}
}

func TestBuildDSN_ForwardsOnlyAllowlisted(t *testing.T) {
	loc := base + "?" + strings.Join(acceptedParams, "&") + "&TimeZone=UTC"
	dsn, err := buildDSN(loc, "c2", "s2", nil)
	require.NoError(t, err)

	var keys []string
	for k := range dsnQuery(t, dsn) {
		keys = append(keys, k)
		_, ok := allowedParams[k]
		require.True(t, ok, "key %q not in the allowlist", k)
	}
	sort.Strings(keys)
	require.Contains(t, keys, "timezone")
}

func TestValidateSource_Placeholders(t *testing.T) {
	d := &driveri{}
	validate := func(loc string) error {
		_, err := d.ValidateSource(&source.Source{Handle: "@x", Location: location.Parse(Type, loc)})
		return err
	}

	require.NoError(t, validate("databricks://${env:X}"))
	require.NoError(t, validate("${keyring:abcdefghjk}"))
	require.NoError(t, validate("databricks://token:${env:PAT}@h:443/sql/1.0/warehouses/abc"))
	// A host placeholder may carry the port, so the port is checked at connect.
	require.NoError(t, validate("databricks://token:${env:PAT}@${env:DBX_HOST}/sql/1.0/warehouses/abc"))
	require.Error(t, validate("databricks://token:${env:PAT}@h.cloud.databricks.com/sql/1.0/warehouses/abc"))
	require.Error(t, validate("databricks://token:${env:PAT}@h:443/sql/1.0/warehouses/abc?catalog=${env:C}"))
	require.Error(t, validate("databricks://token:${env:PAT}@h:443/sql/1.0/warehouses/abc?foo=x"))
	require.Error(t, validate("databricks://token:${env:PAT@h"))
	// A placeholder that completes a percent-escape isn't supported (gh2095).
	require.Error(t, validate("databricks://token:%4${env:PAT}@h:443/sql/1.0/warehouses/abc"))
	require.Error(t, validate("databricks://token:${env:PAT}@h:443/sql/1.0/warehouses/abc%${env:WH}"))
	require.NoError(t, validate(base+"?catalog=c"))
	require.Error(t, validate(base+"?accessToken=SENTINEL"))
}

// TestBuildDSN_ORouting verifies that the encoded ?o= routing suffix in the
// location's path survives buildDSN, and that the driver's endpoint URL,
// built as databricks-sql-go builds it (the DSN's decoded path appended to
// the host and port), carries "o" as a query parameter.
func TestBuildDSN_ORouting(t *testing.T) {
	dsn, err := buildDSN(base+"%3Fo%3D7474651956624955?catalog=c", "", "", nil)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(dsn,
		"token:"+pat+"@h.cloud.databricks.com:443/sql/1.0/warehouses/abc%3Fo%3D7474651956624955?"), dsn)

	u, err := url.Parse("https://" + dsn)
	require.NoError(t, err)
	endpoint, err := url.Parse("https://" + u.Hostname() + ":" + u.Port() + u.Path)
	require.NoError(t, err)
	require.Equal(t, "/sql/1.0/warehouses/abc", endpoint.Path)
	require.Equal(t, "7474651956624955", endpoint.Query().Get("o"))
}

// TestConnParams verifies that completion offers exactly the allowlisted
// parameters.
func TestConnParams(t *testing.T) {
	params := (&driveri{}).ConnParams()
	require.Len(t, params, len(allowedParams))
	for k, vals := range params {
		validate, ok := allowedParams[k]
		require.True(t, ok, k)
		for _, v := range vals {
			require.True(t, validate(v), "%s=%s", k, v)
		}
	}
	require.Equal(t, []string{"true", "false"}, params["ansi_mode"])
	require.Equal(t, []string{"true", "false"}, params["useCloudFetch"])
}

func TestBuildDSN_AnsiModeDefault(t *testing.T) {
	dsn, err := buildDSN(base+"?catalog=c", "", "", nil)
	require.NoError(t, err)
	q := dsnQuery(t, dsn)
	require.Equal(t, []string{"true"}, q["ansi_mode"])

	dsn, err = buildDSN(base+"?ansi_mode=true", "", "", nil)
	require.NoError(t, err)
	q = dsnQuery(t, dsn)
	require.Equal(t, []string{"true"}, q["ansi_mode"])

	dsn, err = buildDSN(base+"?ansi_mode=1", "", "", nil)
	require.NoError(t, err)
	q = dsnQuery(t, dsn)
	require.Equal(t, []string{"true"}, q["ansi_mode"], "a true value is normalized")

	dsn, err = buildDSN(base+"?ansi_mode=TRUE", "", "", nil)
	require.NoError(t, err)
	q = dsnQuery(t, dsn)
	require.Equal(t, []string{"true"}, q["ansi_mode"], "a true value is normalized")
}

// TestBuildDSN_AnsiModePrecedence verifies the ansi_mode precedence: an
// OptAnsiMode set in the options wins over the location's ansi_mode, which
// wins over the default, true.
func TestBuildDSN_AnsiModePrecedence(t *testing.T) {
	optTrue := options.Options{OptAnsiMode.Key(): true}
	optFalse := options.Options{OptAnsiMode.Key(): false}

	testCases := []struct {
		name  string
		query string
		o     options.Options
		want  string
	}{
		{name: "default", query: "?catalog=c", want: "true"},
		{name: "location_false", query: "?ansi_mode=false", want: "false"},
		{name: "location_zero_normalized", query: "?ansi_mode=0", want: "false"},
		{name: "location_true", query: "?ansi_mode=true", want: "true"},
		{name: "option_false_no_location", query: "?catalog=c", o: optFalse, want: "false"},
		{name: "option_false_beats_location_true", query: "?ansi_mode=true", o: optFalse, want: "false"},
		{name: "option_true_beats_location_false", query: "?ansi_mode=false", o: optTrue, want: "true"},
		{name: "unrelated_option", query: "?ansi_mode=false", o: options.Options{"conn.max-open": 3}, want: "false"},
		{
			name: "null_option_falls_through", query: "?ansi_mode=false",
			o: options.Options{OptAnsiMode.Key(): nil}, want: "false",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			dsn, err := buildDSN(base+tc.query, "", "", tc.o)
			require.NoError(t, err)
			require.Equal(t, []string{tc.want}, dsnQuery(t, dsn)["ansi_mode"])
		})
	}
}

// TestSrcDSN_AnsiModeLayers verifies that srcDSN merges the options in ctx
// (the global config) under the source's own options (source config and
// command flags) before applying the ansi_mode precedence.
func TestSrcDSN_AnsiModeLayers(t *testing.T) {
	key := OptAnsiMode.Key()

	testCases := []struct {
		name    string
		global  options.Options
		srcOpts options.Options
		query   string
		want    string
	}{
		{name: "none", query: "?catalog=c", want: "true"},
		{name: "global_only", global: options.Options{key: false}, query: "?catalog=c", want: "false"},
		{name: "global_beats_location", global: options.Options{key: true}, query: "?ansi_mode=false", want: "true"},
		{
			name: "source_beats_global", global: options.Options{key: false},
			srcOpts: options.Options{key: true}, query: "?catalog=c", want: "true",
		},
		{name: "location_only", query: "?ansi_mode=false", want: "false"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.global != nil {
				ctx = options.NewContext(ctx, tc.global)
			}
			src := &source.Source{Handle: "@dbx", Location: location.Parse(drivertype.None, base+tc.query), Options: tc.srcOpts}
			dsn, err := srcDSN(ctx, src)
			require.NoError(t, err)
			require.Equal(t, []string{tc.want}, dsnQuery(t, dsn)["ansi_mode"])
		})
	}
}

// TestConnParams_Classified checks that sq knows whether the value of each param
// that it suggests can be shown.
func TestConnParams_Classified(t *testing.T) {
	for key := range (&driveri{}).ConnParams() {
		require.NotEqual(t, location.ParamUnlisted, location.ClassifyParam(drivertype.Databricks, key), key)
	}
}
