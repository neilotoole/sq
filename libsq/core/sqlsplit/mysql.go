package sqlsplit

// MySQL returns the rules for MySQL and MariaDB. They're for the default
// sql_mode: with NO_BACKSLASH_ESCAPES, a backslash isn't an escape.
//
// As with the databases' own clients, a statement with semicolons in its body,
// such as CREATE PROCEDURE, needs a DELIMITER command before it.
func MySQL() *Rules {
	return &Rules{
		ExtraSpace:       func(r rune) bool { return r == '\v' },
		BacktickQuotes:   true,
		BackslashEscapes: true,
		DashNeedsSpace:   true,
		HashComments:     true,
		VersionComments:  true,
		DelimiterCommand: true,
	}
}
