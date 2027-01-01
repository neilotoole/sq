# shellcheck shell=bash

# sq's version of a function in Cobra's bash completion script. "sq completion
# bash" adds it to the end of the script, where it replaces Cobra's.
#
# Bash splits words at ":" and "=", and replaces only the text after the last
# one, so the text before that must be removed from each suggestion. Cobra's
# version fails for a location such as "postgres://u@h/db?sslmode=dis":
#
# - It removes the text up to the ":", and then looks for all the text up to
#   the "=", which the suggestion no longer starts with.
# - It compares what was typed with a suggestion that may be escaped: "db?"
#   with "db\?".
#
# Cobra calls it twice: the args are the word being completed, and ":" or "=".
__sq_handle_special_char()
{
    # The first call handles both characters.
    [[ $2 == : ]] || return 0
    ((${#COMPREPLY[@]})) || return 0

    # Find the last ":" or "=" that bash splits at: one that isn't escaped or
    # quoted. "start" is the offset in cur of the text after it. "plain" is cur
    # without escapes and quotes, and "len" is the matching offset in that.
    local cur=$1 plain="" quote="" start=0 len=0 i char
    for ((i = 0; i < ${#cur}; i++)); do
        char=${cur:i:1}
        if [[ $char == "$quote" ]]; then
            quote=""
            continue
        elif [[ -z $quote && $char == [\'\"] ]]; then
            quote=$char
            continue
        elif [[ $char == \\ && $quote != \' ]]; then
            # In double quotes, "\" escapes only these characters.
            if [[ -z $quote || ${cur:i+1:1} == [\$\`\"\\] ]]; then
                ((++i))
                char=${cur:i:1}
            fi
        elif [[ -z $quote && $char == [:=] && $COMP_WORDBREAKS == *"$char"* ]]; then
            start=$((i + 1))
            len=$((${#plain} + 1))
        fi
        plain+=$char
    done

    local escaped
    if ((len > 0)); then
        # A suggestion may be escaped or not, whatever the user typed.
        plain=${plain:0:len}
        printf -v escaped %q "$plain"
        for i in "${!COMPREPLY[@]}"; do
            if [[ ${COMPREPLY[i]} == "$escaped"* ]]; then
                COMPREPLY[i]=${COMPREPLY[i]#"$escaped"}
            else
                COMPREPLY[i]=${COMPREPLY[i]#"$plain"}
            fi
        done
    fi

    # Cobra escapes a single suggestion, but not several, because bash may list
    # them. But bash also inserts the start that they share, and if that has a
    # "&", the command would end there. So escape that part, unless:
    # - Bash only lists them (63), or Cobra has escaped them (37 and 42).
    # - They're file or directory names (directives 8 and 16). Bash escapes those.
    # - It's what was typed, so there's nothing to insert.
    ((${#COMPREPLY[@]} > 1)) || return 0
    case ${COMP_TYPE-} in
        37 | 42 | 63) return 0 ;;
    esac
    (((${directive:-0} & 24) == 0)) || return 0

    local reply shared=${COMPREPLY[0]}
    for reply in "${COMPREPLY[@]}"; do
        while [[ $reply != "$shared"* ]]; do
            shared=${shared%?}
        done
    done
    [[ -z $shared || $shared == "${cur:start}" ]] && return 0

    # If the rest were escaped too, they could share a "\" after this part.
    printf -v escaped %q "$shared"
    for i in "${!COMPREPLY[@]}"; do
        COMPREPLY[i]=$escaped${COMPREPLY[i]#"$shared"}
    done
}
