module github.com/neilotoole/sq/tools/ml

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
	github.com/neilotoole/sq v0.0.0
	github.com/stretchr/testify v1.12.1
)

require (
	al.essio.dev/pkg/shellescape v1.6.1 // indirect
	github.com/VividCortex/ewma v1.2.0 // indirect
	github.com/a8m/tree v0.0.0-20240104212747-2c8764a5f17e // indirect
	github.com/acarl005/stripansi v0.0.0-20180116102854-5a71ef0e047d // indirect
	github.com/clipperhouse/uax29/v2 v2.7.0 // indirect
	github.com/djherbis/buffer v1.2.1 // indirect
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/goccy/go-yaml v1.19.2 // indirect
	github.com/google/renameio/v2 v2.0.2 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-colorable v0.1.16 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/mattn/go-runewidth v0.0.34 // indirect
	github.com/ncruces/go-strftime v1.2.2 // indirect
	github.com/otiai10/copy v1.14.1 // indirect
	github.com/otiai10/mint v1.6.3 // indirect
	github.com/samber/lo v1.53.0 // indirect
	github.com/shopspring/decimal v1.6.0 // indirect
	github.com/vbauerster/cupwriter v0.0.6 // indirect
	github.com/vbauerster/mpb/v8 v8.17.1 // indirect
	go.yaml.in/yaml/v3 v3.0.6 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/term v0.49.0 // indirect
	golang.org/x/text v0.45.0 // indirect
)

replace github.com/neilotoole/sq => ../..
