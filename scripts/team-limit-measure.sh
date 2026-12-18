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
#       long each took. Each --stall COMMAND prints a kernel log; lines that
#       report a stall are counted before and after.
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

# counter FILE KEY prints the value of "KEY value" in FILE, or 0.
counter() {
	awk -v key="$2" '$1 == key { v = $2 } END { print v + 0 }' "$1" 2>/dev/null || echo 0
}

stall_lines() {
	sh -c "$1" 2>/dev/null | grep -Eci 'rcu.*stall|soft lockup|hung_task|blocked for more than' || true
}

snapshot() {
	when=$1
	echo "cputime $when $(counter "$cgroup/cpu.stat" usage_usec)"
	for key in max oom oom_kill; do
		echo "mem $when $key $(counter "$cgroup/memory.events" "$key")"
	done
	echo "host $when oom_kill $(counter /proc/vmstat oom_kill)"
	n=0
	while [ "$n" -lt "$stalls" ]; do
		n=$((n + 1))
		echo "stall $n $when $(stall_lines "$(sed -n "${n}p" "$stall_file")")"
	done
}

probe_loop() {
	index=$1
	command=$2
	while [ ! -e "$tmp/stop" ]; do
		start=$(now_us)
		if timeout 5 sh -c "$command" >/dev/null 2>&1; then
			echo "probe $index $(($(now_us) - start))"
		else
			echo "probe $index miss"
		fi
		sleep "$interval"
	done >"$tmp/probe-$index"
}

sample() {
	cgroup='' seconds='' out='' interval=0.2 stalls=0
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT HUP INT TERM
	stall_file=$tmp/stalls
	: >"$stall_file"
	while [ $# -gt 0 ]; do
		case $1 in
		--cgroup) cgroup=$2 ;;
		--seconds) seconds=$2 ;;
		--out) out=$2 ;;
		--interval) interval=$2 ;;
		--stall)
			echo "$2" >>"$stall_file"
			stalls=$((stalls + 1))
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

	snapshot before >"$tmp/out"
	index=0
	for command in "$@"; do
		index=$((index + 1))
		probe_loop "$index" "$command" &
	done
	begin=$(uptime_s)
	sleep "$seconds"
	end=$(uptime_s)
	echo "cputime after $(counter "$cgroup/cpu.stat" usage_usec)" >>"$tmp/out"
	echo "elapsed $(awk -v a="$begin" -v b="$end" 'BEGIN { printf "%.2f", b - a }')" >>"$tmp/out"
	: >"$tmp/stop"
	wait
	snapshot after | grep -v '^cputime ' >>"$tmp/out"
	n=0
	while [ "$n" -lt "$index" ]; do
		n=$((n + 1))
		cat "$tmp/probe-$n" >>"$tmp/out"
	done
	cp "$tmp/out" "$out"
}

# p95 FILE INDEX prints the 95th percentile of probe INDEX in ms, by
# nearest rank, or nothing when it has no timed probe.
p95() {
	awk -v i="$2" '$1 == "probe" && $2 == i && $3 != "miss" { print $3 }' "$1" | sort -n |
		awk '{ v[NR] = $1 } END { if (NR) { r = int(NR * 0.95); if (r < NR * 0.95) r++; printf "%.1f", v[r] / 1000 } }'
}

# delta FILE PREFIX... prints after minus before of the line that starts
# with the PREFIX words.
delta() {
	file=$1
	shift
	awk -v prefix="$*" '
		BEGIN { n = split(prefix, want, " ") }
		{
			for (i = 1; i <= n; i++) if ($i != want[i]) next
			if ($(n + 1) == "before") b = $(n + 2)
			if ($(n + 1) == "after") a = $(n + 2)
		}
		END { print a - b }' "$file"
}

# delta_keyed FILE KIND KEY is delta for lines "KIND before|after KEY value".
delta_keyed() {
	awk -v kind="$2" -v key="$3" '
		$1 == kind && $3 == key && $2 == "before" { b = $4 }
		$1 == kind && $3 == key && $2 == "after" { a = $4 }
		END { print a - b }' "$1"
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
	cores=$(awk -v used="$(delta "$busy" cputime)" -v s="$(counter "$busy" elapsed)" 'BEGIN { if (s <= 0) exit 1; printf "%.2f", used / 1e6 / s }') ||
		die "cpu: $busy has no elapsed time"
	if awk -v c="$cores" -v l="$limit" 'BEGIN { d = int(c * 100 + 0.5) - int(l * 100 + 0.5); if (d < 0) d = -d; exit !(d <= 20) }'; then
		echo "ok    cores used: $cores over $(counter "$busy" elapsed) s (limit $limit, within 0.2)"
	else
		echo "FAIL  cores used: $cores over $(counter "$busy" elapsed) s (limit $limit, within 0.2)"
		fail=1
	fi
	probes=$(awk '$1 == "probe" && $2 > n { n = $2 } END { print n + 0 }' "$busy")
	[ "$probes" -gt 0 ] || die "cpu: $busy has no probe"
	n=0
	while [ "$n" -lt "$probes" ]; do
		n=$((n + 1))
		was=$(p95 "$idle" "$n")
		is=$(p95 "$busy" "$n")
		missing=$(awk -v i="$n" '$1 == "probe" && $2 == i && $3 == "miss" { m++ } END { print m + 0 }' "$busy")
		gap=$(awk -v i="$n" '$1 == "probe" && $2 == i && $3 != "miss" && $3 > g { g = $3 } END { printf "%.1f", g / 1000 }' "$busy")
		line="VM $n echo p95: idle ${was:-none} ms, busy ${is:-none} ms, longest $gap ms, missing $missing"
		if [ -n "$was" ] && [ -n "$is" ] && [ "$missing" -eq 0 ] &&
			awk -v a="$was" -v b="$is" 'BEGIN { exit !(b - a < 50) }'; then
			echo "ok    $line"
		else
			echo "FAIL  $line"
			fail=1
		fi
	done
	n=0
	while [ "$n" -lt "$(awk '$1 == "stall" && $2 > n { n = $2 } END { print n + 0 }' "$busy")" ]; do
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
	echo "      slice reached its cap $(delta_keyed "$2" mem max) times"
	for where in mem host; do
		killed=$(delta_keyed "$2" "$where" oom_kill)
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
