#!/bin/bash
# Open a dedicated Ghostty window. See site/scripts/screencap/README.md.
set -euo pipefail

fail() {
    printf 'screencap-terminal: %s\n' "$1" >&2
    exit 1
}

cols=${COLS-STD}
case "$cols" in
    [Ss][Tt][Dd]) cols=80 ;;
    [Ww][Ii][Dd][Ee]) cols=112 ;;
esac
rows=${ROWS-8}

valid_size() {
    [[ $1 =~ ^[1-9][0-9]{0,4}$ && $1 -ge $2 && $1 -le 65535 ]]
}

valid_size "$cols" 10 || fail "COLS must be STD, WIDE, or an integer from 10 to 65535."
valid_size "$rows" 4 || fail "ROWS must be an integer from 4 to 65535."

[[ $OSTYPE == darwin* ]] || fail "This launcher requires macOS."
[[ -x /bin/zsh ]] || fail "The capture shell requires Zsh at /bin/zsh."
[[ -x /usr/bin/open ]] || fail "Cannot launch Ghostty without /usr/bin/open."
type -P sq >/dev/null || fail "Add sq to PATH. For a local build, see site/scripts/screencap/README.md."

dir=$(cd -- "$(dirname -- "$0")" && pwd -P)
plugin=third_party/zsh-syntax-highlighting
for file in config.ghostty zsh/.zshrc "$plugin/.version" "$plugin/.revision-hash" \
    "$plugin/zsh-syntax-highlighting.zsh" "$plugin/highlighters/main/main-highlighter.zsh"; do
    [[ -f $dir/$file && -r $dir/$file ]] || fail "Missing or unreadable capture file: $dir/$file"
done

app=/Applications/Ghostty.app
if [[ ! -x $app/Contents/MacOS/ghostty ]]; then
    app="$HOME/Applications/Ghostty.app"
fi
ghostty="$app/Contents/MacOS/ghostty"
[[ -x $ghostty ]] || fail "Install Ghostty in /Applications or ~/Applications."

fonts=$("$ghostty" +list-fonts --family="JetBrains Mono NL") ||
    fail "Could not list Ghostty fonts."
grep -Eq '^[[:space:]]*JetBrains Mono NL Regular$' <<< "$fonts" ||
    fail "Install JetBrains Mono NL Regular before launching Ghostty."

# With 6 pt padding on a 2x display, Ghostty 1.4.0 adds one column.
# Check the resulting grid in .zshrc since the window can open on another display.
width=$cols
if [[ $("$ghostty" +version) == "Ghostty 1.4.0"$'\n'* ]]; then
    scale=$(/usr/bin/osascript -l JavaScript -e 'ObjC.import("AppKit"); $.NSScreen.mainScreen.backingScaleFactor') || scale=
    if [[ $scale == 2 ]]; then
        # Ghostty clamps the adjusted width to at least 10 before adding a column.
        (( cols > 10 )) || fail "Ghostty 1.4.0 on this display requires COLS of at least 11."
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
