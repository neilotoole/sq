package cli

import "github.com/neilotoole/sq/cli/output/jsonw"

func exampleCacheLocation() jsonw.CacheLocationInfo {
	return jsonw.CacheLocationInfo{Location: "/home/alex/.cache/sq/f36ac695"}
}

func exampleCacheStat() jsonw.CacheInfo {
	size := int64(4096)
	return jsonw.CacheInfo{Location: exampleCacheLocation().Location, Enabled: true, Size: &size}
}
