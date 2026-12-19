package cli

import (
	"github.com/neilotoole/sq/cli/buildinfo"
	"github.com/neilotoole/sq/cli/hostinfo"
	"github.com/neilotoole/sq/cli/output/jsonw"
)

func exampleVersion() jsonw.VersionInfo {
	return jsonw.VersionInfo{
		Version: "v0.56.2", LatestVersion: "v0.56.2",
		JSONSchema: buildinfo.JSONSchemaFor("rev1"),
		Host:       hostinfo.Info{Platform: "linux", Arch: "amd64", Kernel: "Linux"},
	}
}
