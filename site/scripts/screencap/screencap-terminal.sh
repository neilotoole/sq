#!/bin/bash
# Open a dedicated Ghostty window. See docs/SCREENCAP.md.
set -euo pipefail

fail() {
    printf 'screencap-terminal: %s\n' "$1" >&2
    exit 1
}

cols=${COLS-80}
rows=${ROWS-8}
for size in "$cols" "$rows"; do
    [[ $size =~ ^[1-9][0-9]{0,4}$ && $size -le 65535 ]] ||
        fail "COLS and ROWS must be positive integers up to 65535."
done

[[ $OSTYPE == darwin* ]] || fail "This launcher requires macOS."
dir=$(cd -- "$(dirname -- "$0")" && pwd -P)
app=/Applications/Ghostty.app
if [[ ! -d $app ]]; then
    app="$HOME/Applications/Ghostty.app"
fi
ghostty="$app/Contents/MacOS/ghostty"
[[ -x $ghostty ]] || fail "Install Ghostty in /Applications or ~/Applications."

fonts=$("$ghostty" +list-fonts --family="JetBrains Mono NL") ||
    fail "Could not list Ghostty fonts."
grep -Fxq 'JetBrains Mono NL' <<< "$fonts" ||
    fail "Install JetBrains Mono NL Regular before launching Ghostty."

# With 6 pt padding on a 2x display, Ghostty 1.4.0 adds one column.
# Check the resulting grid in .zshrc since the window can open on another display.
width=$cols
if [[ $("$ghostty" +version) == "Ghostty 1.4.0"$'\n'* && $cols -gt 1 ]]; then
    scale=$(/usr/bin/osascript -l JavaScript -e 'ObjC.import("AppKit"); $.NSScreen.mainScreen.backingScaleFactor') || scale=
    if [[ $scale == 2 ]]; then
        width=$((cols - 1))
    fi
fi

# Pass arguments directly to env, preserving spaces in paths. Start Zsh with
# the caller's choice of sq and sources, independent of personal startup files.
session=(
    "HOME=$HOME" "USER=$USER" "TMPDIR=${TMPDIR:-/tmp}" "PATH=$PATH"
    "LANG=en_US.UTF-8" "SHELL=/bin/zsh" "ZDOTDIR=$dir/zsh"
    "TERM=xterm-ghostty" "TERMINFO=$app/Contents/Resources/terminfo" "COLORTERM=truecolor"
    "SCREENCAP_SIZE=${cols}x${rows}"
)
if [[ -n ${SQ_CONFIG:-} ]]; then
    [[ $SQ_CONFIG == /* ]] || fail "Use an absolute path for SQ_CONFIG."
    session+=("SQ_CONFIG=$SQ_CONFIG")
fi

exec /usr/bin/open -na "$app" --args \
    --config-default-files=false --config-file="$dir/config.ghostty" \
    --window-width="$width" --window-height="$rows" \
    -e /usr/bin/env -i "${session[@]}" /bin/zsh -di
