package cli

import (
	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/hostinfo"
	"github.com/neilotoole/sq/cli/output/jsonw"
)

func exampleVersion() jsonw.VersionInfo {
	return jsonw.VersionInfo{
		Version: "v0.57.0", LatestVersion: "v0.57.0",
		JSONSchema: buildinfo.JSONSchemaFor("rev1"),
		Host:       hostinfo.Info{Platform: "linux", Arch: "amd64", Kernel: "Linux"},
	}
}
