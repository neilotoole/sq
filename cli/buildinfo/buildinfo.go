// Package buildinfo hosts build info variables populated via ldflags.
//
// For testing, you can override the build version
// using envar SQ_BUILD_VERSION (panics if not a valid semver).
package buildinfo

import (
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/neilotoole/sq/jsonschema"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/timez"
)

// DefaultVersion is the default value for Version if not
// set via ldflags.
const DefaultVersion = "v0.0.0-dev"

var (
	// Version is the build version. If not set at build time via
	// ldflags, Version takes the value of DefaultVersion.
	Version = DefaultVersion

	// Commit is the commit hash.
	Commit string

	// Timestamp is the timestamp of when the cli was built.
	Timestamp string

	// UpdateCheck turns automatic update checks on or off for this build.
	// Set it via ldflags to UpdateCheckEnabled or UpdateCheckDisabled:
	//
	//	-X github.com/neilotoole/sq/cli/buildinfo.UpdateCheck=enabled
	//
	// The sq release builds set it to UpdateCheckEnabled. A build that
	// leaves it empty doesn't check automatically, unless sq detects at
	// runtime that it was installed by Homebrew. The user can still turn
	// checks off, and "sq version --check" works in every build.
	UpdateCheck string
)

const (
	// UpdateCheckEnabled is the UpdateCheck value that turns automatic
	// update checks on.
	UpdateCheckEnabled = "enabled"

	// UpdateCheckDisabled is the UpdateCheck value that turns automatic
	// update checks off.
	UpdateCheckDisabled = "disabled"
)

// JSONSchema identifies the schema collection shipped with this build.
type JSONSchema struct { //nolint:govet // Keep revision and catalog first in JSON and YAML.
	// Revision identifies the collection. Several releases can share a revision.
	Revision string `json:"revision" yaml:"revision"`
	// Catalog is the URL of the schema catalog for this revision.
	Catalog string `json:"catalog" yaml:"catalog"`
	// Global maps each global schema name to its URL. Run sq jsonschema NAME to retrieve it offline.
	Global map[string]string `json:"global" yaml:"global"`
}

// JSONSchemaFor returns the same discovery metadata for version and help.
func JSONSchemaFor(revision string) JSONSchema {
	base := "https://sq.io/jsonschema/" + revision + "/"
	globals := map[string]string{"error": base + "error.schema.json"}
	// The help and version examples describe rev1, which predates theme schemas.
	if revision != "rev1" {
		globals["theme"] = base + "theme.schema.json"
	}
	// The first three revisions predate the configuration file schema.
	if revision != "rev1" && revision != "rev2" && revision != "rev3" {
		globals["config"] = base + "config.schema.json"
	}
	return JSONSchema{
		Revision: revision,
		Catalog:  base + "schemacatalog.json",
		Global:   globals,
	}
}

// ConfigSchemaURL pins editor directives to the schema shipped with this build.
func ConfigSchemaURL() string {
	return JSONSchemaFor(jsonschema.Revision()).Global["config"]
}

// Info captures the build and its command output schema revision.
type Info struct { //nolint:govet // field alignment
	JSONSchema JSONSchema `json:"jsonschema" yaml:"jsonschema"`
	Version    string     `json:"version" yaml:"version"`
	Commit     string     `json:"commit,omitempty" yaml:"commit,omitempty"`
	//nolint:revive // revive doesn't recognize yaml omitzero yet
	Timestamp time.Time `json:"timestamp,omitzero" yaml:"timestamp,omitzero"`
}

// String returns a string representation of Info.
func (bi Info) String() string {
	s := bi.Version
	if bi.Commit != "" {
		s += " " + bi.Commit
	}
	if !bi.Timestamp.IsZero() {
		s += " " + bi.Timestamp.Format(timez.RFC3339Z)
	}
	return s
}

// UserAgent returns a string suitable for use in an HTTP User-Agent header.
func (bi Info) UserAgent() string {
	if bi.Version == "" {
		return "sq/0.0.0-dev"
	}

	ua := "sq/" + strings.TrimPrefix(bi.Version, "v")
	return ua
}

// ShortCommit returns the short commit hash.
func (bi Info) ShortCommit() string {
	switch {
	case bi.Commit == "":
		return ""
	case len(bi.Commit) > 7:
		return bi.Commit[:7]
	default:
		return bi.Commit
	}
}

// LogValue implements slog.LogValuer.
func (bi Info) LogValue() slog.Value {
	gv := slog.GroupValue(
		slog.String(lga.Version, bi.Version),
		slog.String(lga.Commit, bi.Commit),
		slog.Time(lga.Timestamp, bi.Timestamp),
	)

	return gv
}

// Get returns Info. If buildinfo.Timestamp cannot be parsed,
// the returned Info.Timestamp will be the zero value.
func Get() Info {
	var t time.Time
	if Timestamp != "" {
		got, err := timez.ParseTimestampUTC(Timestamp)
		if err == nil {
			t = got
		}
	}

	return Info{
		JSONSchema: JSONSchemaFor(jsonschema.Revision()),
		Version:    Version,
		Commit:     Commit,
		Timestamp:  t,
	}
}

func init() { //nolint:gochecknoinits
	if strings.HasSuffix(Version, "~dev") {
		Version = strings.Replace(Version, "~dev", "-dev", 1)
	}

	if Version != "" && !semver.IsValid(Version) {
		// We want to panic here because it is a pipeline/build failure
		// to have an invalid non-empty Version.
		panic("Invalid Info.Version value: " + Version)
	}

	if Timestamp != "" {
		// Make sure Timestamp is normalized
		t := timez.TimestampToRFC3339(Timestamp)
		if t != "" {
			Timestamp = t
		}
	}

	if v, ok := os.LookupEnv(EnvOverrideVersion); ok {
		if !semver.IsValid(v) {
			panic(fmt.Sprintf("Invalid semver value from %s: %s", EnvOverrideVersion, v))
		}

		Version = v
	}
}

// EnvOverrideVersion is used for testing build version, e.g. for
// config upgrades.
const EnvOverrideVersion = `SQ_BUILD_VERSION`

// IsDefaultVersion returns true if Version is empty or DefaultVersion.
func IsDefaultVersion() bool {
	return Version == "" || Version == DefaultVersion
}

// describeSuffix matches what "git describe --dirty" adds to the release tag.
var describeSuffix = regexp.MustCompile(`(-[0-9]+-g[0-9a-f]+)?(-dirty)?$`)

// OlderThan returns true if bi's version is older than release. A "git
// describe" version such as "v0.58.2-7-gabc1234" is ahead of v0.58.2, although
// semver sorts it before v0.58.2.
func (bi Info) OlderThan(release string) bool {
	return semver.Compare(describeSuffix.ReplaceAllString(bi.Version, ""), release) < 0
}
