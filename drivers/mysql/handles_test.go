package mysql_test

import "github.com/neilotoole/sq/testh/sakila"

// handles returns the sakila handles served by the mysql driver: MySQL and
// MariaDB. A test that runs a subtest per handle gets a skip for each handle
// whose envar is unset, so a CI leg runs only the engine it has.
func handles() []string {
	return []string{sakila.My, sakila.Maria}
}
