#!/bin/sh
# team-limit-measure.sh: sample writes the counters and probe times of a
# made-up cgroup, cpu passes only inside every line of its rule, and memory
# fails when the kernel ended a process.
set -eu
script=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)/team-limit-measure.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

mkdir "$tmp/slice"
echo "usage_usec 5000000" >"$tmp/slice/cpu.stat"
printf 'max 3\noom 0\noom_kill 0\n' >"$tmp/slice/memory.events"
echo "rcu: INFO: rcu_sched self-detected stall on CPU" >"$tmp/guest.log"
sh "$script" sample --cgroup "$tmp/slice" --seconds 1 --interval 0.1 --out "$tmp/sample" \
	--stall "cat $tmp/guest.log" -- true false
for want in 'cputime before 5000000' 'cputime after 5000000' 'mem before max 3' 'mem after oom_kill 0' \
	'stall 1 before 1' 'stall 1 after 1' 'probe 2 miss'; do
	grep -qx "$want" "$tmp/sample" || fail "sample has no line \"$want\": $(cat "$tmp/sample")"
done
grep -Eq '^elapsed (0\.9|1\.[0-9])' "$tmp/sample" || fail "sample's elapsed time is not about 1 s"
grep -Eq '^probe 1 [0-9]+$' "$tmp/sample" || fail "sample timed no probe of the first command"

# run LIMIT USED_USEC P95_US: a 60 s busy sample of one VM beside an idle
# one whose echo takes 10 ms.
write() {
	file=$1 used=$2 slow=$3 extra=$4
	{
		echo "cputime before 1000"
		echo "cputime after $((1000 + used))"
		echo "elapsed 60.00"
		echo "stall 1 before 2"
		echo "stall 1 after 2"
		n=0
		while [ "$n" -lt 18 ]; do
			n=$((n + 1))
			echo "probe 1 10000"
		done
		echo "probe 1 $slow"
		echo "probe 1 $slow"
		[ -z "$extra" ] || echo "$extra"
	} >"$file"
}
write "$tmp/idle" 0 10000 ''

verdict() {
	want=$1
	shift
	write "$tmp/busy" "$@"
	if sh "$script" cpu --limit 4 --idle "$tmp/idle" --busy "$tmp/busy" >"$tmp/verdict"; then got=pass; else got=fail; fi
	[ "$got" = "$want" ] || fail "cpu with $* is $got, want $want: $(cat "$tmp/verdict")"
}
verdict pass 240000000 59000 ''
verdict pass 228000000 59000 ''
verdict pass 252000000 59000 ''
verdict fail 226000000 59000 ''
verdict fail 254000000 59000 ''
verdict fail 240000000 60000 ''
verdict fail 240000000 59000 'probe 1 miss'
verdict fail 240000000 59000 'stall 1 after 3'
grep -q 'FAIL  kernel log 1: 1 stall reports' "$tmp/verdict" || fail "cpu does not name the stall report: $(cat "$tmp/verdict")"

memory() {
	want=$1 slice=$2 host=$3
	printf 'mem before max 0\nmem after max 7\nmem before oom_kill 1\nmem after oom_kill %s\nhost before oom_kill 4\nhost after oom_kill %s\n' \
		"$slice" "$host" >"$tmp/run"
	if sh "$script" memory --run "$tmp/run" >"$tmp/verdict"; then got=pass; else got=fail; fi
	[ "$got" = "$want" ] || fail "memory with slice $slice, machine $host is $got, want $want: $(cat "$tmp/verdict")"
}
memory pass 1 4
memory fail 2 4
memory fail 1 5
grep -q 'reached its cap 7 times' "$tmp/verdict" || fail "memory does not report the cap count"

echo "team-limit-measure-test: ok"
