package cli

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExploreRequest(t *testing.T) {
	cmd := newExploreCmd()
	for _, arg := range []string{"@sakila.actor", ".actor"} {
		req, err := parseInspectRequest(cmd, []string{arg})
		require.NoError(t, err)
		require.Equal(t, "actor", req.table)
	}
}
