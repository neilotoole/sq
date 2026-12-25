#!/usr/bin/env bash
# Generate CMD.help.txt file for each sq command,
# using "sq help CMD --all > CMD.help.txt". The generated
# help text is included from the corresponding markdown
# file.

set -eo pipefail
export NO_COLOR=1

# Always execute in this dir
cd -- "$(dirname "$0")"

# Keep local settings and custom drivers out of the published examples.
config_dir="$(mktemp -d)"
trap 'rm -rf "$config_dir"' EXIT
export SQ_CONFIG="$config_dir"

cmds=(
  "add"
  "completion"
  "completion bash"
  "completion zsh"
  "completion fish"
  "completion powershell"
  "cache clear"
  "cache disable"
  "cache enable"
  "cache location"
  "cache stat"
  "cache tree"
  "config location"
  "config ls"
  "config get"
  "config set"
  "config edit"
  "config export"
  "config keyring"
  "config keyring ls"
  "config keyring prune"
  "config keyring create"
  "config keyring update"
  "config keyring get"
  "config keyring rm"
  "config keyring migrate"
  "config theme"
  "config theme browse"
  "config theme ls"
  "config theme set"
  "config theme show"
  "diff"
  "driver ls"
  "explore"
  "group"
  "help"
  "inspect"
  "jsonschema config"
  "jsonschema error"
  "jsonschema theme"
  "ls"
  "mv"
  "ping"
  "rm"
  "skill"
  "skill install"
  "skill ls"
  "skill status"
  "sql"
  "src"
  "tbl copy"
  "tbl drop"
  "tbl truncate"
  "version"
   )

rm -f ./*.help.txt
rm -f ./*.output.txt

normalize_help_output() {
  sed "s#${HOME}#\$HOME#g"
}

for cmd in "${cmds[@]}"; do
  # space -> dash, e.g. "driver ls" -> "driver-ls"
  dest="${cmd// /-}.help.txt"

  # shellcheck disable=SC2086
  sq help $cmd --all | normalize_help_output > "$dest"
done

# Keep the overview short and the command reference complete.
sq --help | normalize_help_output > sq-overview.help.txt
sq help --all | normalize_help_output > sq.help.txt

# Show output for some commands
sq driver ls | normalize_help_output > driver-ls.output.txt


# For each option, we want to get the help text for that option
# as returned by "sq config set OPT --help", and output that help
# text into a file in the ./options dir.
#
# First, we get the names of each option from "sq config ls -jv" piped
# to jq to get the key. Those keys go into the array opt_keys.
IFS=$'\n' read -r -d '' -a opt_keys < <( sq config ls -jv | jq -r '.[] | .key' && printf '\0' )

mkdir -p ./options
rm -f ./options/*.help.txt

# For each element of opt_keys, generate the help text.
for opt in "${opt_keys[@]}"; do
  dest="./options/${opt}.help.txt"

  # Trim the first two lines, as they contain generic text.
  # Also trim the last two lines, as they always contain a message linking
  # to the sq.io site: those lines are superfluous.
  sq config set "$opt" --help | tail -n +3 | sed '$d' | sed '$d' | normalize_help_output > "$dest"
done
