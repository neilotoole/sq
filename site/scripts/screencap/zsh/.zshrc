# Only the capture shell uses this startup directory.
unset HISTFILE
setopt COMBINING_CHARS
PROMPT='%B%F{cyan}$%f%b '
RPROMPT=''

# Clear the macOS login banner and scrollback only in the initial Ghostty window.
if [[ -n $SCREENCAP_SIZE && -t 1 ]]; then
    printf '\e[H\e[2J\e[3J'
fi

# We skip /etc/zshrc, so load the line editor before the plugin registers its hooks.
zmodload zsh/zle
source "$ZDOTDIR/../third_party/zsh-syntax-highlighting/zsh-syntax-highlighting.zsh"

# Ghostty can start Zsh before applying the requested window size.
if [[ -n $SCREENCAP_SIZE ]]; then
    repeat 10; do
        [[ ${COLUMNS}x${LINES} == "$SCREENCAP_SIZE" ]] && break
        /bin/sleep 0.05
    done
    if [[ ${COLUMNS}x${LINES} != "$SCREENCAP_SIZE" ]]; then
        print -u2 "Expected $SCREENCAP_SIZE, got ${COLUMNS}x${LINES}. Resize before capturing."
    fi
    unset SCREENCAP_SIZE
fi
