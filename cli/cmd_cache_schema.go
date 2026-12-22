package cli

import (
	"github.com/neilotoole/sq/cli/output/jsonw"
	"github.com/neilotoole/sq/internal/outputschema"
)

func cacheLocationContracts() []outputschema.Contract {
	return []outputschema.Contract{{
		Title: "sq cache location --json", Description: "Location of the cache directory.",
		Root: outputschema.RootOf[jsonw.CacheLocationInfo]().WithExamples(exampleCacheLocation()),
	}}
}

func cacheStatContracts() []outputschema.Contract {
	return []outputschema.Contract{{
		Title: "sq cache stat --json", Description: "Cache location, status and size.",
		Root: outputschema.RootOf[jsonw.CacheInfo]().
			WithConstraints(outputschema.Minimum("size", 0)).WithExamples(exampleCacheStat()),
	}}
}
