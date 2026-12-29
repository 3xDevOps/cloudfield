#!/bin/sh
# team-limit-measure.sh: measures whether a CPU quota or a memory cap on one
# slice of session VMs stalls a guest or lets the kernel end one. Run it as
# root on a test machine that holds made-up data only. See
# engineering/team-limits.md for the whole run.
#
#   sample  --cgroup DIR --seconds N --out FILE [--interval SECONDS]
#           [--stall COMMAND]... -- PROBE [PROBE...]
#       Reads DIR's CPU time and memory events before and after N seconds.
#       Meanwhile it runs each PROBE, one command a VM that types one line
#       into the VM and waits for its echo, again and again, and writes how
#       long each took. For the busy sample, supply one --stall COMMAND per
#       probe. Each prints a kernel log to check for stalls before and after.
#       Use the same probe commands in the same order for idle and busy.
#   cpu     --limit CORES --idle FILE --busy FILE
#       Passes when the busy sample used CORES within 0.2, every probe's
#       95th percentile is under 50 ms above its idle one, no probe is
#       missing and no stall was reported.
#   memory  --run FILE
#       Passes when the kernel ended nothing for memory during the sample,
#       in the slice or on the machine.
set -eu

die() {
	echo "team-limit-measure: $*" >&2
	exit 2
}

# Monotonic seconds, to 10 ms.
uptime_s() { cut -d' ' -f1 /proc/uptime; }

now_us() { echo $(($(date +%s%N) / 1000)); }

counter() {
	awk -v key="$2" '
		$1 == key {
			if (NF != 2) exit 1
			if (key == "elapsed") {
				if ($2 !~ /^[0-9]+(\.[0-9]+)?$/ || $2 <= 0) exit 1
			} else if ($2 !~ /^[0-9]+$/) exit 1
			value = $2
			count++
		}
		END { if (count != 1) exit 1; print value }
	' "$1" || die "invalid or missing $2 in $1"
}

snapshot() {
	when=$1
	for key in max oom oom_kill; do
		value=$(counter "$cgroup/memory.events" "$key")
		echo "mem $when $key $value"
	done
	value=$(counter /proc/vmstat oom_kill)
	echo "host $when oom_kill $value"
	n=0
	while [ "$n" -lt "$stalls" ]; do
		n=$((n + 1))
		command=$(cat "$tmp/stall-$n")
		sh -c "$command" >"$tmp/log" || die "sample: kernel log $n failed ($when)"
		[ -s "$tmp/log" ] || die "sample: empty kernel log $n ($when)"
		lines=$(grep -Eci 'rcu.*stall|soft lockup|hung_task|blocked for more than' "$tmp/log") ||
			[ "$?" -eq 1 ] || die "sample: cannot read kernel log $n ($when)"
		echo "stall $n $when $lines"
	done
}

probe_loop() {
	index=$1
	command=$2
	while [ -d "$tmp" ] && [ ! -e "$tmp/stop" ]; do
		start=$(now_us)
		if timeout -k 1 5 sh -c "$command" >/dev/null 2>&1; then
			echo "probe $index $(($(now_us) - start))"
		else
			echo "probe $index miss"
		fi
		[ -e "$tmp/stop" ] || sleep "$interval"
	done >"$tmp/probe-$index"
}

cleanup() {
	trap '' HUP INT TERM
	: >"$tmp/stop"
	if [ -n "$timer" ]; then kill "$timer" 2>/dev/null || :; fi
	wait
	rm -rf "$tmp"
}

sample() {
	cgroup='' seconds='' out='' interval=0.2 stalls=0 timer='' workers=''
	tmp=$(mktemp -d)
	trap cleanup EXIT
	trap 'exit 1' HUP INT TERM
	while [ $# -gt 0 ]; do
		case $1 in
		--cgroup) cgroup=$2 ;;
		--seconds) seconds=$2 ;;
		--out) out=$2 ;;
		--interval) interval=$2 ;;
		--stall)
			stalls=$((stalls + 1))
			printf '%s' "$2" >"$tmp/stall-$stalls"
			;;
		--)
			shift
			break
			;;
		*) die "sample: unknown argument $1" ;;
		esac
		shift 2
	done
	[ -r "$cgroup/cpu.stat" ] || die "sample: $cgroup/cpu.stat is not readable"
	[ -n "$seconds" ] && [ -n "$out" ] || die "sample: --seconds and --out are required"
	[ "$stalls" -eq 0 ] || [ "$stalls" -eq "$#" ] || die "sample: supply one --stall per probe"

	snapshot before >"$tmp/out"
	index=0
	for command in "$@"; do
		index=$((index + 1))
		digest=$(printf '%s' "$command" | sha256sum)
		echo "probe-id $index ${digest%% *}" >>"$tmp/out"
		probe_loop "$index" "$command" &
		workers="$workers $!"
	done
	before=$(counter "$cgroup/cpu.stat" usage_usec)
	begin=$(uptime_s)
	sleep "$seconds" &
	timer=$!
	wait "$timer"
	timer=''
	end=$(uptime_s)
	after=$(counter "$cgroup/cpu.stat" usage_usec)
	: >"$tmp/stop"
	for worker in $workers; do wait "$worker"; done
	echo "cputime before $before" >>"$tmp/out"
	echo "cputime after $after" >>"$tmp/out"
	elapsed=$(awk -v a="$begin" -v b="$end" 'BEGIN { printf "%.2f", b - a }')
	echo "elapsed $elapsed" >>"$tmp/out"
	snapshot after >>"$tmp/out"
	n=0
	while [ "$n" -lt "$index" ]; do
		n=$((n + 1))
		cat "$tmp/probe-$n" >>"$tmp/out"
	done
	cp "$tmp/out" "$out"
}

# Sample numbers start at 1 and have no gaps.
count_vms() {
	awk -v kind="$2" '
		$1 == kind {
			if ($2 !~ /^[1-9][0-9]*$/) exit 1
			if (kind == "probe" && (NF != 3 || ($3 != "miss" && $3 !~ /^[0-9]+$/))) exit 1
			if (!seen[$2]++) count++
			if ($2 > last) last = $2
		}
		END { if (!count || count != last) exit 1; print count }
	' "$1" || die "cpu: missing or invalid $2 rows in $1"
}

probe_ids() {
	awk -v count="$2" '
		$1 == "probe-id" {
			n++
			if (NF != 3 || $2 !~ /^[1-9][0-9]*$/ || $2 != n) exit 1
			if (length($3) != 64 || $3 !~ /^[0-9a-f]+$/) exit 1
			print $3
		}
		END { if (n != count) exit 1 }
	' "$1" || die "cpu: missing or invalid probe IDs in $1"
}

# Nearest rank in microseconds, or nothing when there is no timed probe.
p95() {
	awk -v i="$2" '$1 == "probe" && $2 == i && $3 != "miss" { print $3 }' "$1" | sort -n |
		awk '{ v[NR] = $1 } END { if (NR) { r = int(NR * 0.95); if (r < NR * 0.95) r++; print v[r] } }'
}

# delta FILE KIND [KEY]. The VM number precedes the snapshot name on
# stall rows, while memory event names follow it.
delta() {
	awk -v kind="$2" -v key="${3:-}" '
		$1 == kind {
			if (kind == "stall" && $2 != key) next
			if ((kind == "mem" || kind == "host") && $3 != key) next
			when = kind == "stall" ? $3 : $2
			if (NF != (kind == "cputime" ? 3 : 4) || $NF !~ /^[0-9]+$/) exit 1
			if (when != "before" && when != "after") exit 1
			if (when in value) exit 1
			value[when] = $NF
		}
		END {
			if (!("before" in value) || !("after" in value)) exit 1
			printf "%.0f\n", value["after"] - value["before"]
		}
	' "$1" || die "invalid or missing $2${3:+ $3} snapshots in $1"
}

cpu() {
	limit='' idle='' busy=''
	while [ $# -gt 0 ]; do
		case $1 in
		--limit) limit=$2 ;;
		--idle) idle=$2 ;;
		--busy) busy=$2 ;;
		*) die "cpu: unknown argument $1" ;;
		esac
		shift 2
	done
	[ -n "$limit" ] && [ -r "$idle" ] && [ -r "$busy" ] || die "cpu: --limit, --idle and --busy are required"
	fail=0
	used=$(delta "$busy" cputime)
	elapsed=$(counter "$busy" elapsed)
	if ! awk -v used="$used" -v s="$elapsed" -v l="$limit" 'BEGIN {
		cores = used / (s * 1e6)
		ok = cores >= l - 0.2 && cores <= l + 0.2
		printf "%-6scores used: %.2f over %s s (limit %s, within 0.2)\n", ok ? "ok" : "FAIL", cores, s, l
		exit !ok
	}'; then
		fail=1
	fi
	probes=$(count_vms "$busy" probe)
	idle_probes=$(count_vms "$idle" probe)
	logs=$(count_vms "$busy" stall)
	[ "$idle_probes" -eq "$probes" ] || die "cpu: idle and busy probes differ"
	[ "$logs" -eq "$probes" ] || die "cpu: need one busy kernel log per probe"
	idle_ids=$(probe_ids "$idle" "$probes")
	busy_ids=$(probe_ids "$busy" "$probes")
	[ "$idle_ids" = "$busy_ids" ] || die "cpu: idle and busy probe commands or order differ"
	n=0
	while [ "$n" -lt "$probes" ]; do
		n=$((n + 1))
		was=$(p95 "$idle" "$n")
		is=$(p95 "$busy" "$n")
		if ! awk -v i="$n" -v a="$was" -v b="$is" '
			function ms(us) { return us == "" ? "none" : sprintf("%.1f", us / 1000) }
			$1 == "probe" && $2 == i {
				busy = FILENAME == ARGV[2]
				total[busy]++
				if ($3 == "miss") { missing++; lost[busy]++ }
				else if (busy && $3 > gap) gap = $3
			}
			END {
				ok = a != "" && b != "" && !missing && b - a < 50000
				printf "%-6sVM %d echo p95: idle %s ms, busy %s ms, longest %.1f ms, missing %d\n", \
					ok ? "ok" : "FAIL", i, ms(a), ms(b), gap / 1000, missing
				printf "      idle lost %d/%d, busy lost %d/%d", lost[0], total[0], lost[1], total[1]
				if (a != "" && b != "") printf ", p95 change %+.3f ms", (b - a) / 1000
				print ""
				exit !ok
			}
		' "$idle" "$busy"; then
			fail=1
		fi
	done
	n=0
	while [ "$n" -lt "$logs" ]; do
		n=$((n + 1))
		reports=$(delta "$busy" stall "$n")
		if [ "$reports" -eq 0 ]; then
			echo "ok    kernel log $n: no stall report"
		else
			echo "FAIL  kernel log $n: $reports stall reports"
			fail=1
		fi
	done
	return "$fail"
}

memory() {
	[ "${1:-}" = --run ] && [ -r "${2:-}" ] || die "memory: --run FILE is required"
	fail=0
	reached=$(delta "$2" mem max)
	echo "      slice reached its cap $reached times"
	for where in mem host; do
		killed=$(delta "$2" "$where" oom_kill)
		name=slice
		[ "$where" = mem ] || name=machine
		if [ "$killed" -eq 0 ]; then
			echo "ok    $name: the kernel ended nothing for memory"
		else
			echo "FAIL  $name: the kernel ended $killed processes for memory"
			fail=1
		fi
	done
	return "$fail"
}

mode=${1:-}
[ $# -gt 0 ] && shift
case $mode in
sample) sample "$@" ;;
cpu) cpu "$@" ;;
memory) memory "$@" ;;
*) die "usage: team-limit-measure.sh sample|cpu|memory ...; see the head of this file" ;;
esac
