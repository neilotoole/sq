package cli

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNeedsCompletionFlagProbe(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		finished []string
		word     string
		want     bool
	}{
		{name: "bare_flag_name", word: "--dr"},
		{name: "bare_shorthand", word: "-d"},
		{name: "lone_dash_operand", finished: []string{"-"}, word: "--dr"},
		{name: "operand_with_equals", word: "path=value"},
		{name: "attached_value", word: "--driver=po", want: true},
		{name: "attached_short_value", word: "-d=po", want: true},
		{name: "earlier_flag", finished: []string{"--monochrome"}, word: "--dr", want: true},
		{name: "separate_value", finished: []string{"--driver"}, word: "po", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, needsCompletionFlagProbe(tc.finished, tc.word))
		})
	}
}
