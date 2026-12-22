package termz

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/neilotoole/sq/libsq/core/colorz"
)

func TestColorDepth(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name string
		env  map[string]string
		win  bool
		want colorz.Depth
	}{
		{name: "empty", want: colorz.Depth16},
		{name: "xterm", env: map[string]string{"TERM": "xterm"}, want: colorz.Depth16},
		{name: "256color", env: map[string]string{"TERM": "xterm-256color"}, want: colorz.Depth256},
		{name: "screen_256color", env: map[string]string{"TERM": "screen-256color"}, want: colorz.Depth256},
		{name: "colorterm_truecolor", env: map[string]string{"COLORTERM": "truecolor"}, want: colorz.DepthTrue},
		{
			name: "colorterm_24bit", env: map[string]string{"COLORTERM": "24bit", "TERM": "xterm"},
			want: colorz.DepthTrue,
		},
		{
			name: "colorterm_other", env: map[string]string{"COLORTERM": "yes", "TERM": "xterm"},
			want: colorz.Depth16,
		},
		{name: "windows_console", win: true, want: colorz.DepthTrue},
		{name: "wt_session", env: map[string]string{"WT_SESSION": "abc"}, want: colorz.DepthTrue},
		{name: "direct", env: map[string]string{"TERM": "xterm-direct"}, want: colorz.DepthTrue},
		{name: "kitty", env: map[string]string{"TERM": "xterm-kitty"}, want: colorz.DepthTrue},
		{name: "ghostty", env: map[string]string{"TERM": "xterm-ghostty"}, want: colorz.DepthTrue},
		{name: "alacritty", env: map[string]string{"TERM": "alacritty"}, want: colorz.DepthTrue},
		{name: "foot_extra", env: map[string]string{"TERM": "foot-extra"}, want: colorz.DepthTrue},
		{name: "suffix_truecolor", env: map[string]string{"TERM": "tmux-truecolor"}, want: colorz.DepthTrue},
		{name: "suffix_24bit", env: map[string]string{"TERM": "konsole-24bit"}, want: colorz.DepthTrue},
		{name: "force_2", env: map[string]string{"FORCE_COLOR": "2"}, want: colorz.Depth256},
		{
			name: "force_2_keeps_truecolor", env: map[string]string{"FORCE_COLOR": "2", "COLORTERM": "truecolor"},
			want: colorz.DepthTrue,
		},
		{name: "force_3", env: map[string]string{"FORCE_COLOR": "3"}, want: colorz.DepthTrue},
		{
			name: "force_1_never_lowers", env: map[string]string{"FORCE_COLOR": "1", "TERM": "xterm-256color"},
			want: colorz.Depth256,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			getenv := func(k string) string { return tc.env[k] }
			require.Equal(t, tc.want, colorDepth(getenv, tc.win))
		})
	}
}
