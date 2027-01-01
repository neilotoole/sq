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

    local cur=$1 char before len=0
    # Bash doesn't split at an escaped character, so mask those.
    local masked=${cur//\\?/xx}
    for char in : =; do
        if [[ $masked == *"$char"* && $COMP_WORDBREAKS == *"$char"* ]]; then
            before=${masked%"${masked##*"$char"}"}
            ((${#before} > len)) && len=${#before}
        fi
    done

    local i plain escaped
    if ((len > 0)); then
        # Without -r, read removes the backslashes.
        # shellcheck disable=SC2162
        IFS= read plain <<<"${cur:0:len}"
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
    # "&", the command would end there. So escape them, unless bash only lists
    # them (63), or Cobra has escaped them already (37 and 42).
    ((${#COMPREPLY[@]} > 1)) || return 0
    case ${COMP_TYPE-} in
        37 | 42 | 63) return 0 ;;
    esac

    local reply shared=${COMPREPLY[0]}
    for reply in "${COMPREPLY[@]}"; do
        while [[ $reply != "$shared"* ]]; do
            shared=${shared%?}
        done
    done
    # If that's what was typed, there's nothing to insert.
    [[ $shared == "${cur:len}" ]] && return 0

    for i in "${!COMPREPLY[@]}"; do
        printf -v escaped %q "${COMPREPLY[i]}"
        COMPREPLY[i]=$escaped
    done
}
