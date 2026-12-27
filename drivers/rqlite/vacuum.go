package rqlite

// isVacuum reports whether sql is exactly one VACUUM statement, apart from
// comments and extra semicolons. It's false if there's another statement too,
// even a second VACUUM.
func isVacuum(sql string) bool {
	var vacuum, ended bool
	for tok := range sqlTokens(sql) {
		switch {
		case tok == ";":
			ended = vacuum
		case ended:
			return false
		case !vacuum:
			if tok != "VACUUM" {
				return false
			}
			vacuum = true
		}
	}
	return vacuum
}
