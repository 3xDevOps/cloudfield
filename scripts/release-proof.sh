#!/bin/sh
# release-proof.sh: reads an aether-server log on stdin and checks its record
# of timed releases (docs/failure-handling.md, "Release after an agent
# finishes"). Every time a sandbox was due must end one of four ways: the
# sandbox was released within the grace after it, something held it and the
# log says what, the time moved before it came, or it stopped applying. It
# prints each release that was late or early, each due time nothing answered,
# each hold with its reason and a summary, and exits 1 when a release was
# late, early or missing, when a line of the record cannot be read, or when
# the log holds no record at all.
#
#   journalctl -u aether-server --since -7d | sh scripts/release-proof.sh
#
# --grace is how many seconds after its time a release may come (300).
# --now is the Unix time the log was taken; without it the last line's time
# stands in, and a sandbox due less than the grace before it is not judged.
set -eu

grace=300
now=
while [ $# -gt 0 ]; do
	case $1 in
	--grace | --now)
		[ $# -ge 2 ] || { echo "release-proof: $1 needs a value" >&2; exit 2; }
		case $2 in '' | *[!0-9]*) echo "release-proof: $1 takes a whole number of seconds, not $2" >&2; exit 2 ;; esac
		if [ "$1" = --grace ]; then grace=$2; else now=$2; fi
		shift 2
		;;
	*)
		echo "usage: release-proof.sh [--grace seconds] [--now unix-time] <log" >&2
		exit 2
		;;
	esac
done

awk -v grace="$grace" -v now="$now" '
function field(name,    re) {
	re = " " name "=[^ ]+"
	if (!match($0, re)) {
		return ""
	}
	return substr($0, RSTART + length(name) + 2, RLENGTH - length(name) - 2)
}

# unanswered counts the time run was due as missing when nothing released or
# held its sandbox by at, more than the grace after it.
function unanswered(run, at) {
	if ((run in due) && held[run] == "" && at > due[run] + grace) {
		missing++
		printf "missing: %s (%s) was due at %d and nothing released or held it by %d\n", run, rule[run], due[run], at
	}
}

match($0, /scheduler: timed release [a-z]+/) {
	what = substr($0, RSTART + 25, RLENGTH - 25)
	if (what != "due" && what != "held" && what != "done" && what != "off") {
		next
	}
	run = field("run")
	d = field("due_unix")
	at = field("at_unix")
	if (run == "" || d !~ /^[0-9]+$/ || at !~ /^[0-9]+$/) {
		unread++
		printf "unreadable: %s\n", $0
		next
	}
	d += 0
	at += 0
	lines++
	if (at > last) {
		last = at
	}
	if (what == "due") {
		unanswered(run, at)
		due[run] = d
		rule[run] = field("rule")
		held[run] = ""
		next
	}
	if (!(run in due) || due[run] != d) {
		# The line that set this time is older than the log.
		due[run] = d
		rule[run] = field("rule")
		held[run] = ""
	}
	if (what == "held") {
		reason = substr($0, index($0, " reason=") + 8)
		gsub(/^"|"$/, "", reason)
		held[run] = reason
		holds++
		printf "held: %s (%s) due at %d: %s\n", run, rule[run], d, reason
	} else if (what == "done") {
		if (at < d) {
			early++
			printf "early: %s (%s) was released %d s before its time %d\n", run, rule[run], d - at, d
		} else if (held[run] != "") {
			afterhold++
		} else if (at > d + grace) {
			late++
			printf "late: %s (%s) was released %d s after its time %d\n", run, rule[run], at - d, d
		} else {
			ontime++
		}
		delete due[run]
	} else {
		unanswered(run, at)
		delete due[run]
	}
}

END {
	if (now == "") {
		now = last
	}
	for (run in due) {
		unanswered(run, now + 0)
		if (held[run] != "") {
			stillheld++
		} else if (now + 0 <= due[run] + grace) {
			pending++
		}
	}
	printf "release-proof: %d on time, %d after a hold, %d late, %d early, %d missing, %d held now, %d not yet due, %d holds logged, %d lines unreadable\n", ontime, afterhold, late, early, missing, stillheld, pending, holds, unread
	if (lines == 0) {
		print "release-proof: the log holds no record of a timed release"
		exit 1
	}
	if (late + early + missing + unread > 0) {
		exit 1
	}
}
'
