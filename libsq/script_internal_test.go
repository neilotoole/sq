package libsq

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/sqlsplit"
)

func TestSetsAutocommit(t *testing.T) {
	for stmt, want := range map[string]struct{ off, ok bool }{
		"SET autocommit = 0":                                {true, true},
		"SET AUTOCOMMIT=OFF":                                {true, true},
		"SET autocommit := false":                           {true, true},
		"SET autocommit = '0'":                              {true, true},
		"SET SESSION autocommit = 0":                        {true, true},
		"SET @@autocommit = 0":                              {true, true},
		"SET @@session.autocommit = 0":                      {true, true},
		"SET @old = @@autocommit, @@autocommit = 0":         {true, true},
		"SET @@GLOBAL.autocommit = 0, autocommit = 0":       {true, true},
		"SET autocommit = 1":                                {false, true},
		"SET autocommit = ON":                               {false, true},
		"SET autocommit = @old":                             {false, true},
		"SET autocommit = 0, sql_mode = '', autocommit = 1": {false, true},
		"SET @autocommit = 0":                               {false, false},
		"SET GLOBAL autocommit = 0":                         {false, false},
		"SET @@global.autocommit = 0":                       {false, false},
		"SET @old = @@autocommit":                           {false, false},
		"SET @old = @@autocommit, unique_checks = 0":        {false, false},
		"SET TRANSACTION READ ONLY":                         {false, false},
		"SET autocommit":                                    {false, false},
	} {
		toks, err := sqlsplit.Tokens(stmt, sqlsplit.MySQL())
		require.NoError(t, err, stmt)
		off, ok := setsAutocommit(toks)
		require.Equal(t, want.ok, ok, stmt)
		require.Equal(t, want.off, off, stmt)
	}
}
