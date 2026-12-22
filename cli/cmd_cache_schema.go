package cli

import (
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/cli/schemagen"
)

func cacheLocationContracts() []schemagen.Contract {
	return []schemagen.Contract{{
		Title: "sq cache location --json", Description: "Location of the cache directory.",
		Root: schemagen.RootOf[jsonw.CacheLocationInfo]().WithExamples(exampleCacheLocation()),
	}}
}

func cacheStatContracts() []schemagen.Contract {
	return []schemagen.Contract{{
		Title: "sq cache stat --json", Description: "Cache location, status and size.",
		Root: schemagen.RootOf[jsonw.CacheInfo]().
			WithConstraints(schemagen.Minimum("size", 0)).WithExamples(exampleCacheStat()),
	}}
}
