module github.com/neilotoole/sq

go 1.27.5

// godebug x509negativeserial=1 is set here because of an issue with older
// SQL Server versions not doing the right thing with X509 certs (see RFC 5280).
// This has been an issue since Go 1.23 became stricter about certs.
// See:
// - https://pkg.go.dev/crypto/x509#ParseCertificate
//   Before Go 1.23, ParseCertificate accepted certificates with negative serial
//   numbers. This behavior can be restored by including "x509negativeserial=1"
//   in the GODEBUG environment variable.
// - https://github.com/burningalchemist/sql_exporter/issues/729
// - https://github.com/influxdata/telegraf/issues/16309#issuecomment-2612865201
godebug x509negativeserial=1

require (
	al.essio.dev/pkg/shellescape v1.6.1
	charm.land/bubbles/v2 v2.2.2
	charm.land/bubbletea/v2 v2.4.1
	cloud.google.com/go v0.123.0
	cloud.google.com/go/bigquery v1.87.0
	github.com/ClickHouse/clickhouse-go/v2 v2.52.0
	github.com/Masterminds/sprig/v3 v3.3.0
	github.com/a8m/tree v0.0.0-20240104212747-2c8764a5f17e
	github.com/alecthomas/chroma/v2 v2.27.0
	github.com/antlr4-go/antlr/v4 v4.13.1
	github.com/apache/cassandra-gocql-driver/v2 v2.2.0
	github.com/atotto/clipboard v0.1.4
	github.com/c2h5oh/datasize v0.0.0-20231215233829-aa82cc1e6500
	github.com/charmbracelet/colorprofile v0.4.3
	github.com/charmbracelet/x/ansi v0.12.0
	github.com/charmbracelet/x/exp/teatest/v2 v2.0.0-20261220002019-573528d801cf
	github.com/clipperhouse/uax29/v2 v2.7.0
	github.com/databricks/databricks-sql-go/v2 v2.1.0
	github.com/djherbis/buffer v1.2.1
	// duckdb-go bundles the DuckDB engine itself, as prebuilt static libraries
	// pulled in via the duckdb-go-bindings modules below. Its version encodes the
	// engine version as v2.MMmmPP.x, so v2.10505.0 is DuckDB 1.5.5. Bumping this
	// dep therefore upgrades the database engine, not just the Go wrapper. An
	// engine upgrade can change the on-disk storage format (a file written by a
	// newer DuckDB may not open in an older one, including other DuckDB clients
	// on the user's machine), alter SQL semantics and type handling, and grow the
	// sq binary. Before bumping, read the DuckDB release notes for the new engine
	// version and run the DuckDB driver tests. When the engine version changes,
	// update the Docker CLI pin and license notices under packages/docker in the
	// same change. Use "go get github.com/duckdb/duckdb-go/v2@<ver>" to update
	// the bindings modules together.
	github.com/duckdb/duckdb-go/v2 v2.20001.0
	github.com/dustin/go-humanize v1.1.0
	github.com/ecnepsnai/osquery v1.0.1
	github.com/emirpasic/gods v1.18.1
	github.com/go-sql-driver/mysql v1.11.0
	github.com/goccy/go-graphviz v0.2.10
	github.com/goccy/go-yaml v1.19.2
	github.com/google/renameio/v2 v2.0.2
	github.com/google/uuid v1.6.0
	github.com/h2non/filetype v1.1.3
	github.com/invopop/jsonschema v0.14.0
	github.com/itchyny/gojq v0.12.21
	github.com/jackc/pgx/v5 v5.13.0
	github.com/mattn/go-colorable v0.1.16
	github.com/mattn/go-runewidth v0.0.33
	github.com/mattn/go-sqlite3 v1.14.55
	github.com/microsoft/go-mssqldb v1.12.0
	github.com/mitchellh/go-wordwrap v1.0.1
	github.com/muesli/mango-cobra v1.3.0
	github.com/muesli/roff v0.1.0
	github.com/ncruces/go-strftime v1.2.1
	github.com/neilotoole/jsoncolor v0.11.0
	github.com/neilotoole/oncecache v0.1.0
	github.com/neilotoole/shelleditor v0.7.0
	github.com/neilotoole/slogt v1.1.0
	github.com/neilotoole/streamcache v0.4.0
	github.com/neilotoole/tailbuf v0.1.1
	github.com/otiai10/copy v1.14.1
	github.com/pb33f/ordered-map/v2 v2.3.2
	github.com/pkg/profile v1.7.0
	github.com/rqlite/gorqlite v0.0.0-20260504155303-50d445fd0ab9
	github.com/rs/zerolog v1.35.1
	github.com/ryboe/q v1.1.0
	github.com/samber/lo v1.53.0
	github.com/segmentio/encoding v0.5.4 // benchmark comparison only; see cli/output/jsonw/internal/benchmark_test.go
	github.com/shopspring/decimal v1.6.0
	github.com/sijms/go-ora/v2 v2.9.1-0.20260319160952-ef646cf075eb
	github.com/spf13/cobra v1.10.2
	github.com/spf13/pflag v1.1.0
	github.com/stretchr/testify v1.12.1
	github.com/vbauerster/mpb/v8 v8.17.0
	github.com/xo/dburl v0.26.1
	// Although usql is a large module, Go's DCE (Dead Code Elimination)
	// mechanism should minimize the impact on the sq binary size. Plus, there
	// is significant functionality in usql that sq may take advantag eof in the
	// future.
	github.com/xo/usql v0.21.6
	github.com/xuri/excelize/v2 v2.11.1
	github.com/zalando/go-keyring v0.2.9
	go.uber.org/atomic v1.12.0
	go.uber.org/goleak v1.3.0
	golang.org/x/exp v0.0.0-20261109185158-a52e3aef5920
	golang.org/x/mod v0.44.0
	golang.org/x/sync v0.25.0
	golang.org/x/sys v0.51.0
	golang.org/x/term v0.49.0
	golang.org/x/text v0.45.0
	gopkg.in/inf.v0 v0.9.1
	gopkg.in/yaml.v3 v3.0.1
)

require (
	cloud.google.com/go/auth v0.24.7 // indirect
	cloud.google.com/go/auth/oauth2adapt v0.3.1 // indirect
	cloud.google.com/go/compute/metadata v0.10.0 // indirect
	cloud.google.com/go/iam v1.15.1 // indirect
	dario.cat/mergo v1.0.2 // indirect
	filippo.io/edwards25519 v1.2.0 // indirect
	github.com/Azure/go-ansiterm v0.0.0-20261006220739-8c912ac31dd4 // indirect
	github.com/ClickHouse/ch-go v0.76.0 // indirect
	github.com/Masterminds/goutils v1.1.1 // indirect
	github.com/Masterminds/semver/v3 v3.5.0 // indirect
	github.com/VividCortex/ewma v1.2.0 // indirect
	github.com/acarl005/stripansi v0.0.0-20180116102854-5a71ef0e047d // indirect
	github.com/andybalholm/brotli v1.3.0 // indirect
	github.com/apache/arrow-go/v18 v18.9.0 // indirect
	github.com/apache/thrift v0.25.0 // indirect
	github.com/aymanbagabas/go-udiff v0.4.1 // indirect
	github.com/bahlo/generic-list-go v0.2.0 // indirect
	github.com/bits-and-blooms/bitset v1.24.6 // indirect
	github.com/buger/jsonparser v1.6.1 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/charmbracelet/ultraviolet v0.0.0-20261204153200-39a299002c94 // indirect
	github.com/charmbracelet/x/exp/golden v0.1.0 // indirect
	github.com/charmbracelet/x/term v0.2.2 // indirect
	github.com/charmbracelet/x/termios v0.1.1 // indirect
	github.com/charmbracelet/x/windows v0.2.2 // indirect
	github.com/clipperhouse/displaywidth v0.11.0 // indirect
	github.com/coreos/go-oidc/v3 v3.21.0 // indirect
	github.com/danieljoos/wincred v1.2.3 // indirect
	github.com/databricks/databricks-sql-kernel-bindings/lib/darwin_amd64 v1.7.0 // indirect
	github.com/databricks/databricks-sql-kernel-bindings/lib/darwin_arm64 v1.7.0 // indirect
	github.com/databricks/databricks-sql-kernel-bindings/lib/linux_amd64 v1.7.0 // indirect
	github.com/databricks/databricks-sql-kernel-bindings/lib/linux_arm v1.7.0 // indirect
	github.com/databricks/databricks-sql-kernel-bindings/lib/linux_arm64 v1.7.0 // indirect
	github.com/databricks/databricks-sql-kernel-bindings/lib/windows_amd64 v1.7.0 // indirect
	github.com/databricks/databricks-sql-kernel-bindings/lib/windows_arm64 v1.7.0 // indirect
	github.com/disintegration/imaging v1.6.2 // indirect
	github.com/dlclark/regexp2/v2 v2.8.0 // indirect
	github.com/duckdb/duckdb-go-bindings v0.20001.0 // indirect
	github.com/felixge/fgprof v0.9.5 // indirect
	github.com/felixge/httpsnoop v1.1.0 // indirect
	github.com/flopp/go-findfont v0.1.0 // indirect
	github.com/fogleman/gg v1.3.0 // indirect
	github.com/go-faster/city v1.0.1 // indirect
	github.com/go-faster/errors v0.8.0 // indirect
	github.com/go-jose/go-jose/v4 v4.1.6 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/go-viper/mapstructure/v2 v2.5.0 // indirect
	github.com/goccy/go-json v0.12.0 // indirect
	github.com/godbus/dbus/v5 v5.2.2 // indirect
	github.com/gohxs/readline v0.0.0-20171011095936-a780388e6e7c // indirect
	github.com/golang-jwt/jwt/v5 v5.3.1 // indirect
	github.com/golang-sql/civil v0.0.0-20220223132316-b832511892a9 // indirect
	github.com/golang-sql/sqlexp v0.1.0 // indirect
	github.com/golang/freetype v0.0.0-20170609003504-e2365dfdc4a0 // indirect
	github.com/google/flatbuffers v25.12.19+incompatible // indirect
	github.com/google/pprof v0.0.0-20260906184651-6331bc6350fe // indirect
	github.com/google/s2a-go v0.1.11 // indirect
	github.com/googleapis/enterprise-certificate-proxy v0.3.26 // indirect
	github.com/googleapis/gax-go/v2 v2.27.1 // indirect
	github.com/huandu/xstrings v1.5.0 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/itchyny/timefmt-go v0.1.9 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	github.com/jeandeaual/go-locale v0.0.0-20250612000132-0ef82f21eade // indirect
	github.com/kenshaw/rasterm v0.1.17 // indirect
	github.com/klauspost/compress v1.20.4 // indirect
	github.com/klauspost/cpuid/v2 v2.4.2 // indirect
	github.com/lucasb-eyer/go-colorful v1.4.1 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/mattn/go-sixel v0.0.12 // indirect
	github.com/mitchellh/copystructure v1.2.0 // indirect
	github.com/mitchellh/reflectwalk v1.0.2 // indirect
	github.com/moby/term v0.5.2 // indirect
	github.com/muesli/cancelreader v0.2.2 // indirect
	github.com/muesli/mango v0.2.0 // indirect
	github.com/muesli/mango-pflag v0.2.0 // indirect
	github.com/nathan-fiscaletti/consolesize-go v0.0.0-20260406063853-3bac975de715 // indirect
	github.com/neilotoole/fifomu v0.2.0 // indirect
	github.com/otiai10/mint v1.6.3 // indirect
	github.com/paulmach/orb v0.14.0 // indirect
	github.com/pb33f/go-yaml v0.1.0 // indirect
	github.com/pierrec/lz4/v4 v4.1.33 // indirect
	github.com/pkg/browser v0.0.0-20240102092130-5ac0b6a4141c // indirect
	github.com/pkg/errors v0.9.1 // indirect
	github.com/richardlehane/mscfb v1.0.9 // indirect
	github.com/richardlehane/msoleps v1.0.6 // indirect
	github.com/rivo/uniseg v0.4.8-0.20261110175422-3a370411ca06 // indirect
	github.com/segmentio/asm v1.2.1 // indirect
	github.com/soniakeys/quant v1.0.0 // indirect
	github.com/spf13/cast v1.10.0 // indirect
	github.com/tetratelabs/wazero v1.12.0 // indirect
	github.com/tiendc/go-deepcopy v1.7.2 // indirect
	github.com/vbauerster/cupwriter v0.0.5 // indirect
	github.com/xo/tblfmt v0.18.3 // indirect
	github.com/xo/terminfo v1.0.0 // indirect
	github.com/xuri/efp v0.0.3-0.20260924042702-217b81952dec // indirect
	github.com/xuri/nfp v0.0.2-0.20250530014748-2ddeb826f9a9 // indirect
	github.com/yookoala/realpath v1.0.0 // indirect
	github.com/zeebo/xxh3 v1.1.0 // indirect
	go.duckdb.org/libduckdb/darwin-amd64 v0.20001.0 // indirect
	go.duckdb.org/libduckdb/darwin-arm64 v0.20001.0 // indirect
	go.duckdb.org/libduckdb/linux-amd64 v0.20001.0 // indirect
	go.duckdb.org/libduckdb/linux-arm64 v0.20001.0 // indirect
	go.duckdb.org/libduckdb/windows-amd64 v0.20001.0 // indirect
	go.opentelemetry.io/auto/sdk v1.2.2 // indirect
	go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc v0.72.0 // indirect
	go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp v0.72.0 // indirect
	go.opentelemetry.io/otel v1.48.0 // indirect
	go.opentelemetry.io/otel/log v1.48.0 // indirect
	go.opentelemetry.io/otel/metric v1.48.0 // indirect
	go.opentelemetry.io/otel/trace v1.48.0 // indirect
	go.yaml.in/yaml/v3 v3.0.6 // indirect
	golang.org/x/crypto v0.61.0 // indirect
	golang.org/x/image v0.46.0 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/oauth2 v0.38.0 // indirect
	golang.org/x/telemetry v0.0.0-20261116191925-e77a43154acb // indirect
	golang.org/x/time v0.16.0 // indirect
	google.golang.org/api v0.319.0 // indirect
	google.golang.org/genproto v0.0.0-20261123191846-1e707ab9fbc2 // indirect
	google.golang.org/genproto/googleapis/api v0.0.0-20261208174415-ec42e8b014cb // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261208174415-ec42e8b014cb // indirect
	google.golang.org/grpc v1.86.0 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
)
