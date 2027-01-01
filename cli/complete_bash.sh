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
    local cur=$1 plain="" quote="" start=0 len=0 quote_start quote_len i char
    for ((i = 0; i < ${#cur}; i++)); do
        char=${cur:i:1}
        if [[ $char == "$quote" ]]; then
            quote=""
            continue
        elif [[ -z $quote && $char == [\'\"] ]]; then
            quote=$char
            quote_start=$((i + 1)) quote_len=${#plain}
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

    if [[ -n $quote ]]; then
        # The cursor is inside quotes, and bash replaces the text after the
        # opening one.
        start=$quote_start len=$quote_len
    fi

    local before=${plain:0:len} typed=${plain:len} escaped
    if ((len > 0)); then
        # A suggestion may be escaped or not, whatever the user typed.
        printf -v escaped %q "$before"
        for i in "${!COMPREPLY[@]}"; do
            if [[ ${COMPREPLY[i]} == "$escaped"* ]]; then
                COMPREPLY[i]=${COMPREPLY[i]#"$escaped"}
            else
                COMPREPLY[i]=${COMPREPLY[i]#"$before"}
            fi
        done
    fi

    # Cobra escapes a single suggestion, but not several, because bash may list
    # them. But bash also inserts the start that they share. If the user typed
    # "\&", that would replace it with "&", which ends the command. So put back
    # what was typed, unless:
    # - Bash only lists them (63), or Cobra has escaped them (37 and 42).
    # - They're file or directory names (directives 8 and 16). Bash escapes those.
    ((${#COMPREPLY[@]} > 1)) || return 0
    [[ ${cur:start} != "$typed" ]] || return 0
    case ${COMP_TYPE-} in
        37 | 42 | 63) return 0 ;;
    esac
    (((${directive:-0} & 24) == 0)) || return 0
    for i in "${!COMPREPLY[@]}"; do
        COMPREPLY[i]=${cur:start}${COMPREPLY[i]#"$typed"}
    done
}
