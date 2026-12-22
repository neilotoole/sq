package cli

import (
	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/output/jsonw"
)

func exampleConfigLocation() jsonw.ConfigInfo {
	return jsonw.ConfigInfo{Location: "/home/alex/.config/sq", Origin: config.OriginDefault}
}
