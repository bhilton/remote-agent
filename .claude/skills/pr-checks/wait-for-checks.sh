#!/usr/bin/env bash
#
# Waits until no check of a pull request's head commit is pending, then prints
# the result and exits.
#
#   wait-for-checks.sh [--timeout DURATION] [PULL-REQUEST]
#
# PULL-REQUEST is a URL or a number; without one it is the pull request of
# the current branch. DURATION is what `gh event listen --timeout` takes:
# seconds, or a duration such as 90s or 30m. The default is 30m.
#
# Exit status:
#   0  every check passed
#   1  at least one check did not pass; their names are printed
#   2  timed out while a check was pending, or before any was reported
#   3  the pull request was merged or closed
#   4  the wait itself failed: wrong usage, or an error from gh
#
# The wait does not poll. It listens with `gh event listen` and reads the
# state of the pull request each time the listener prints a line. Three
# things about that command shape the script (`gh event listen --help`):
#
# - Events from before the listener attached are not replayed. So the first
#   read comes after the listener says it is attached, never before.
# - Every check suite sends an event of its own when it completes. So one
#   event does not mean the checks are done; each event leads to a read.
# - Events are lost while the stream is disconnected. The listener prints a
#   line when it attaches again, which leads to a read, and after a timeout
#   the state is read once more before anything is reported.
#
# Works with bash 3.2 and the BSD tools of macOS as well as with GNU tools.

set -u

readonly PROGRAM=wait-for-checks
readonly SUITE=com.github.pull_request.check_suite.status.changed.v1
readonly EVENTS=$SUITE,com.github.pull_request.state.changed.v1,com.github.pull_request.head.changed.v1

# The exit status of `gh event listen` when its timeout is reached.
readonly LISTEN_TIMED_OUT=8

# Turns the pull request into lines: its state, its head commit, then one
# line per check with a verdict (pass, pending or fail), the name and the
# detail behind the verdict, separated by tabs.
#
# A check that completed with anything but success, neutral or skipped counts
# as failed. That includes a cancelled one: it did not show that the commit
# is good.
readonly SNAPSHOT='
def verdict:
  if .__typename == "StatusContext" then
    [(if .state == "SUCCESS" then "pass"
      elif .state == "PENDING" or .state == "EXPECTED" then "pending"
      else "fail" end), .context, .state]
  elif .status != "COMPLETED" then ["pending", .name, .status]
  elif .conclusion == "SUCCESS" or .conclusion == "NEUTRAL" or .conclusion == "SKIPPED" then
    ["pass", .name, .conclusion]
  else ["fail", .name, .conclusion] end;
.state, .headRefOid,
((.statusCheckRollup // [])[] | verdict | .[2] |= ascii_downcase | @tsv)'

timeout=30m
listener=
workdir=
head_changed=no

usage() {
  echo "usage: $PROGRAM.sh [--timeout DURATION] [PULL-REQUEST]" >&2
}

die() {
  echo "$PROGRAM: $*" >&2
  exit 4
}

log() {
  echo "$PROGRAM: $(date -u +%FT%TZ) $*" >&2
}

stop_listener() {
  [ -n "$listener" ] || return 0
  kill "$listener" 2>/dev/null
  # The shell would otherwise print that a job was terminated.
  wait "$listener" 2>/dev/null
  listener=
}

cleanup() {
  stop_listener
  [ -z "$workdir" ] || rm -rf "$workdir"
}

# Runs gh and keeps what it writes to standard error for the case that it
# fails. gh adds a hint of several lines to some commands that succeed, and
# a wait would print it once for every read.
quiet_gh() {
  gh "$@" 2>"$workdir/errors" && return 0
  cat "$workdir/errors" >&2
  return 1
}

# Reads the pull request into pr_state, pr_head and checks.
read_state() {
  local snapshot
  snapshot=$(quiet_gh pr view "$url" --json state,headRefOid,statusCheckRollup --jq "$SNAPSHOT") ||
    die "could not read $url"
  pr_state=$(sed -n 1p <<<"$snapshot")
  pr_head=$(sed -n 2p <<<"$snapshot")
  checks=$(sed 1,2d <<<"$snapshot")
}

# count VERDICT: how many checks have it. Without one, how many there are.
count() {
  awk -F '\t' -v verdict="${1:-}" \
    'NF && (verdict == "" || $1 == verdict) { n++ } END { print n + 0 }' <<<"$checks"
}

# names VERDICT: the checks that have it, one per line, indented.
names() {
  awk -F '\t' -v verdict="$1" '$1 == verdict { print "  " $2 " (" $3 ")" }' <<<"$checks"
}

# How many workflow runs of the head commit have not completed. The commit
# has to be given in full: an abbreviated one matches no run.
unfinished_runs() {
  quiet_gh run list --repo "$repo" --commit "$pr_head" --json status \
    --jq '[.[] | select(.status != "completed")] | length'
}

# Succeeds when the checks of the head commit have all finished.
finished() {
  local total pending runs
  total=$(count)
  pending=$(count pending)
  # No check at all means the checks have not been created yet, which is the
  # state of a pull request for a moment after it is opened and after each
  # push. Taking it for "nothing is pending" would report success before
  # anything ran.
  if [ "$total" -eq 0 ] || [ "$pending" -gt 0 ]; then
    log "$1 checks=$total pending=$pending"
    return 1
  fi
  # A workflow run can be unfinished while every check it has created so far
  # is complete: a job that waits for another job gets its check only when
  # it starts. The run is asked only once the checks look finished.
  runs=$(unfinished_runs) || die "could not read the workflow runs of $pr_head"
  log "$1 checks=$total pending=$pending unfinished_runs=$runs"
  [ "$runs" -eq 0 ]
}

where() {
  echo "$url at ${pr_head:0:7}"
}

# Prints that the pull request is no longer open, and exits.
report_not_open() {
  echo "$url is $(tr '[:upper:]' '[:lower:]' <<<"$pr_state"); nothing to wait for"
  exit 3
}

# Prints the result of checks that have all finished, and exits.
report_finished() {
  local runs
  local failed
  failed=$(count fail)
  if [ "$failed" -eq 0 ]; then
    echo "$(where): all checks passed ($(count))"
    exit 0
  fi
  echo "$(where): $failed of $(count) checks did not pass"
  names fail
  exit 1
}

report_timed_out() {
  if [ "$(count)" -eq 0 ]; then
    echo "$(where): timed out after $timeout, and no check was reported"
  elif [ "$(count pending)" -eq 0 ]; then
    echo "$(where): timed out after $timeout; all $(count) reported checks are complete, but a workflow run is not"
  else
    echo "$(where): timed out after $timeout with $(count pending) of $(count) checks pending"
    names pending
  fi
  exit 2
}

# Listens until the pull request reaches an end, which exits the script, or
# until the head commit changes, which sets head_changed, or until the
# listener stops by itself, which returns its exit status.
listen() {
  local line watched_head='' status phase
  head_changed=no
  gh event listen --resource "$url" --follow --timeout "$timeout" \
    --event "$EVENTS" --jq .type >"$workdir/lines" 2>&1 &
  listener=$!

  # Every line leads to a read: an event, and also what the listener says
  # when it attaches. The wording of a status message is no contract.
  while IFS= read -r line; do
    log "gh: $line"
    for phase in immediate confirmation; do
      # The suite event can precede the checks or runs becoming current.
      # Confirm once, then wait for another event even if still pending.
      if [ "$phase" = confirmation ]; then
        [ "$line" = "$SUITE" ] || break
        sleep 1
      fi
      read_state
      [ "$pr_state" = OPEN ] || report_not_open
      if [ -n "$watched_head" ] && [ "$pr_head" != "$watched_head" ]; then
        echo "$PROGRAM: the head changed to ${pr_head:0:7}; starting over" >&2
        head_changed=yes
        stop_listener
        return 0
      fi
      watched_head=$pr_head
      if finished "$phase"; then report_finished; fi
    done
  done <"$workdir/lines"

  wait "$listener"
  status=$?
  listener=
  return "$status"
}

while [ $# -gt 0 ]; do
  case $1 in
    --timeout)
      [ $# -ge 2 ] || { usage; exit 4; }
      timeout=$2
      shift 2
      ;;
    --timeout=*)
      timeout=${1#--timeout=}
      shift
      ;;
    -h | --help)
      usage
      exit 0
      ;;
    -*)
      usage
      exit 4
      ;;
    *) break ;;
  esac
done
[ $# -le 1 ] || { usage; exit 4; }

trap cleanup EXIT
trap 'exit 4' INT TERM
workdir=$(mktemp -d "${TMPDIR:-/tmp}/$PROGRAM.XXXXXX") || die "could not create a directory"
mkfifo "$workdir/lines" || die "could not create a pipe"

# A number, or nothing, means a pull request of the repository gh finds from
# the current directory. The listener takes a URL only.
# ${1+...} and not "$@": bash 3.2 takes an empty "$@" for an unset variable.
url=$(quiet_gh pr view ${1+"$1"} --json url --jq .url) || die "could not find the pull request"
repo=${url%/pull/*}

# A push starts new checks, so a changed head gets a new listener and with
# it the whole timeout again.
while :; do
  listen
  status=$?
  [ "$head_changed" = yes ] || break
done

[ "$status" -eq "$LISTEN_TIMED_OUT" ] || die "gh event listen ended with status $status"

# The last event may have been lost, so the timeout is not the answer yet.
read_state
[ "$pr_state" = OPEN ] || report_not_open
if finished timeout; then report_finished; fi
report_timed_out
