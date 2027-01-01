#!/bin/bash

# -----------------------------------------------------------------------------------------------------------
# Script Name: log.bash
# Version: 1.11.3
#
# Description: A collection of logging utility functions for bash scripts that
#              provide colored and formatted console output.
#
# Functions:
#   get_terminal_width : Get current terminal width (max 120 chars)
#   log                : Basic white text logging
#   log_dim            : Dimmed white text logging
#   log_info           : Blue text for info messages
#   log_info_dim       : Dimmed blue text for info messages
#   log_success        : Green checkmark with dimmed green text for success messages
#   log_error          : Red X symbol with dimmed red text for error messages
#   log_warning        : Yellow triangle with dimmed yellow text for warnings
#   log_indent          : Indent (2 spaces) and call any log function (usage: log_indent log_success "message")
#   log_separator      : Print a separator line across terminal width
#   log_centered       : Print centered text
#   log_verbose        : Log message only if VERBOSE environment variable is true
#   log_banner         : Display ASCII art banner with colored text
#   log_spinner_frame  : Print frame N of the braille spinner, for scripts that redraw their own status line
#   log_spinner_start  : Animate a spinner, message and elapsed time on stderr until log_spinner_stop
#   log_spinner_stop   : Stop the spinner started by log_spinner_start and clear its line
#   hyperlink_open     : Start an OSC 8 terminal hyperlink to a URL (not a color code)
#   hyperlink_close    : End the OSC 8 hyperlink started by hyperlink_open
# -----------------------------------------------------------------------------------------------------------
# Usage Example: source scripts/log.bash
# -----------------------------------------------------------------------------------------------------------

# -----------------------------------------------------------------------------------------------------------
# Global variables
# -----------------------------------------------------------------------------------------------------------
: "${VERBOSE:=false}"
: "${LOG_SPINNER_PID:=}"

# -----------------------------------------------------------------------------------------------------------
# ANSI color codes
# -----------------------------------------------------------------------------------------------------------
RED='\033[91m'
GREEN='\033[92m'
YELLOW='\033[93m'
BLUE='\033[94m'
WHITE='\033[97m'
RESET='\033[0m'
DIM='\033[2m'

# Braille "dots" spinner frames (the cli-spinners "dots" set)
LOG_SPINNER_FRAMES=("⠋" "⠙" "⠹" "⠸" "⠼" "⠴" "⠦" "⠧" "⠇" "⠏")

# -----------------------------------------------------------------------------------------------------------
# Function: get_terminal_width
# Description: Get current terminal width (max 120 chars). 80 when tput cannot tell, for example when TERM
#              is unset in CI or cron.
# -----------------------------------------------------------------------------------------------------------
get_terminal_width() {
  local width
  width=$(tput cols 2>/dev/null) || width=""
  case "$width" in
    '' | 0 | *[!0-9]*) width=80 ;;
  esac
  if [ "$width" -gt 120 ]; then
    width=120
  fi
  echo "$width"
}

# -----------------------------------------------------------------------------------------------------------
# Basic Logging functions for consistent console output
# -----------------------------------------------------------------------------------------------------------

log() {
  echo -e "${WHITE} $1${RESET}"
}

log_dim() {
  echo -e "${DIM}${WHITE} $1${RESET}"
}

log_info() {
  echo -e "${BLUE} $1${RESET}"
}

log_info_dim() {
  echo -e "${DIM}${BLUE} $1${RESET}"
}

log_success() {
  echo -e " ${GREEN}✔${RESET} ${DIM}${GREEN} $1${RESET}"
}

log_error() {
  echo -e " ${RED}🅇${RESET}  ${DIM}${RED}$1${RESET}"
}

log_warning() {
  echo -e " ${YELLOW}▲${RESET}  ${DIM}${YELLOW}$1${RESET}"
}

# -----------------------------------------------------------------------------------------------------------
# Function: log_separator
# Description: Print a separator line across terminal width
# -----------------------------------------------------------------------------------------------------------
log_separator() {
  local terminal_width
  terminal_width=$(get_terminal_width)
  printf "=-%.0s" $(seq 1 $((terminal_width / 2)))
  echo "="
}

# -----------------------------------------------------------------------------------------------------------
# Function: log_indent
# Description: Indent (2 spaces) and call any log function (usage: log_indent log_success "message")
# -----------------------------------------------------------------------------------------------------------
log_indent() {
  local log_func=$1
  shift
  printf "  "
  $log_func "$@"
}

# -----------------------------------------------------------------------------------------------------------
# Function: log_centered
# Description: Center a message in the terminal.
# -----------------------------------------------------------------------------------------------------------
log_centered() {
  local terminal_width
  local message="$1"
  terminal_width=$(get_terminal_width)

  # Calculate padding
  local padding=$(((terminal_width - ${#message}) / 2))

  # Create padding string
  local pad_str
  pad_str=$(printf '%*s' "$padding" '')

  # Print centered message
  echo -e "${pad_str}${message}"
}

# -----------------------------------------------------------------------------------------------------------
# Function: log_verbose
# Description: Log message only if VERBOSE environment variable is true
# -----------------------------------------------------------------------------------------------------------
log_verbose() {
  if [[ "${VERBOSE:-false}" == "true" ]]; then
    log_info_dim "$*"
  fi
}

# -----------------------------------------------------------------------------------------------------------
# Function: log_spinner_frame
# Description: Print frame N of the spinner (wraps around), with no newline. For scripts that redraw their
#              own status line, e.g. printf '\r%s working' "$(log_spinner_frame "$tick")"
# -----------------------------------------------------------------------------------------------------------
log_spinner_frame() {
  local n="${1:-0}"
  printf '%s' "${LOG_SPINNER_FRAMES[n % ${#LOG_SPINNER_FRAMES[@]}]}"
}

# -----------------------------------------------------------------------------------------------------------
# Function: log_spinner_start
# Description: Animate a spinner, message and elapsed time on stderr while a long task runs, until
#              log_spinner_stop. Does nothing when stderr is not a terminal, so logs stay clean.
#              Stop it from an EXIT trap too (trap log_spinner_stop EXIT), or an early exit leaves it
#              running. It is a background job, so a bare `wait` would also wait for it.
# Usage: log_spinner_start "Analyzing repo"; long_task; log_spinner_stop
# -----------------------------------------------------------------------------------------------------------
log_spinner_start() {
  local message="${1:-}"
  [[ -t 2 ]] || return 0
  log_spinner_stop
  (
    local i=0 start=$SECONDS elapsed
    while kill -0 $$ 2>/dev/null; do
      elapsed=$((SECONDS - start))
      printf "\r\033[K ${BLUE}%s${RESET} ${DIM}%s %dm%02ds${RESET}" \
        "${LOG_SPINNER_FRAMES[i % ${#LOG_SPINNER_FRAMES[@]}]}" "$message" \
        $((elapsed / 60)) $((elapsed % 60)) >&2
      i=$((i + 1))
      sleep 0.1
    done
  ) &
  LOG_SPINNER_PID=$!
}

# -----------------------------------------------------------------------------------------------------------
# Function: log_spinner_stop
# Description: Stop the spinner started by log_spinner_start and clear its line. Safe to call when no
#              spinner is running.
# -----------------------------------------------------------------------------------------------------------
log_spinner_stop() {
  [[ -n "${LOG_SPINNER_PID:-}" ]] || return 0
  kill "$LOG_SPINNER_PID" 2>/dev/null || true
  wait "$LOG_SPINNER_PID" 2>/dev/null || true
  LOG_SPINNER_PID=""
  printf '\r\033[K' >&2
}

# -----------------------------------------------------------------------------------------------------------
# Function: hyperlink_open / hyperlink_close
# Description: Make the text printed between the two calls a clickable OSC 8 terminal hyperlink. Terminals
#              without OSC 8 support show the text alone. Callers decide when to use them, e.g. only when
#              stdout is a terminal, so escape codes stay out of log files.
# Usage: hyperlink_open "file:///tmp/report.html"; printf 'report.html'; hyperlink_close
# -----------------------------------------------------------------------------------------------------------
HYPERLINK_ESC=$'\033'

hyperlink_open() {
  printf '%s]8;;%s\033\\' "$HYPERLINK_ESC" "$1"
}

hyperlink_close() {
  printf '%s]8;;\033\\' "$HYPERLINK_ESC"
}

# -----------------------------------------------------------------------------------------------------------
# Function: log_banner
# Description: Show script banner. A bit of je ne sais quoi for your project.
#
# To generate your project name logo use this site:
#   https://patorjk.com/software/taag/#p=display&f=ANSI+Shadow&t=SQ+ML
#
# -----------------------------------------------------------------------------------------------------------
log_banner() {

  echo -e "
    ${DIM}${YELLOW}███████╗ ██████╗     ███╗   ███╗██╗
    ${DIM}${YELLOW}██╔════╝██╔═══██╗    ████╗ ████║██║
    ${DIM}${YELLOW}███████╗██║   ██║    ██╔████╔██║██║
    ${DIM}${YELLOW}╚════██║██║▄▄ ██║    ██║╚██╔╝██║██║
    ${DIM}${YELLOW}███████║╚██████╔╝    ██║ ╚═╝ ██║███████╗
    ${DIM}${YELLOW}╚══════╝ ╚══▀▀═╝     ╚═╝     ╚═╝╚══════╝
    ${RESET}"
}

# -----------------------------------------------------------------------------------------------------------
# Example usage
# -----------------------------------------------------------------------------------------------------------
if [[ "${BASH_SOURCE[0]}" == "${0}" ]]; then
  log_separator
  log_banner
  log "This is a normal message."
  log_dim "This is a dim message."
  log_info "This is an info message."
  log_info_dim "This is a dim info message."
  log_success "This is a success message."
  log_warning "This is a warning message."
  log_error "This is an error message."
  log_indent log_success "This is an indented message."
  log_centered "This is a centered message"
  printf ' This is a '
  hyperlink_open "https://sq.io"
  printf 'hyperlink'
  hyperlink_close
  printf '.\n'
  log_spinner_start "This is a spinner while a long task runs..."
  sleep 2
  log_spinner_stop
  log_separator
fi
