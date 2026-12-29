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
echo "usage_usec 0" >"$tmp/slice/cpu.stat"
printf 'max 3\noom 0\noom_kill 0\n' >"$tmp/slice/memory.events"
echo "rcu: INFO: rcu_sched self-detected stall on CPU" >"$tmp/guest.log"
# Charge five CPU seconds per log read, outside the timed window.
export sample_slice="$tmp/slice"
charge='read -r key used <"$sample_slice/cpu.stat"; echo "usage_usec $((used + 5000000))" >"$sample_slice/cpu.stat"; echo boot'
sh "$script" sample --cgroup "$sample_slice" --seconds 1 --interval 0.1 --out "$tmp/sample" \
	--stall "cat $tmp/guest.log" --stall "$charge" -- true false
for want in 'cputime before 5000000' 'cputime after 5000000' 'mem before max 3' 'mem after oom_kill 0' \
	'stall 1 before 1' 'stall 1 after 1' 'stall 2 before 0' 'stall 2 after 0' 'probe 2 miss'; do
	grep -qx "$want" "$tmp/sample" || fail "sample has no line \"$want\": $(cat "$tmp/sample")"
done
grep -Eq '^elapsed (0\.9|1\.[0-9])' "$tmp/sample" || fail "sample's elapsed time is not about 1 s"
grep -Eq '^probe 1 [0-9]+$' "$tmp/sample" || fail "sample timed no probe of the first command"

reject_sample() {
	if sh "$script" sample --cgroup "$sample_slice" --seconds 0.1 --out "$tmp/bad" "$@" 2>"$tmp/error"; then
		fail "sample accepted $*"
	fi
}
reject_sample --stall false -- true
reject_sample --stall true -- true
reject_sample --stall 'echo boot; exit 1' -- true
reject_sample --stall 'echo boot; mkdir "$sample_slice/once"' -- true
reject_sample --stall 'echo boot' -- true true
mv "$sample_slice/memory.events" "$sample_slice/saved"
reject_sample -- true
printf 'max 3\noom 0\noom_kill unknown\n' >"$sample_slice/memory.events"
reject_sample -- true
mv "$sample_slice/saved" "$sample_slice/memory.events"

# Hold the worker at its interval until the sampler signals it to stop.
# Exit on a removed directory too so a broken sampler cannot leak a loop.
mkdir "$tmp/bin" "$tmp/work"
cat >"$tmp/bin/sleep" <<'EOF'
#!/bin/sh
set -eu
attempts=500
pause() {
	attempts=$((attempts - 1))
	[ "$attempts" -gt 0 ] || exit 1
	/bin/sleep 0.01
}
if [ "$1" = 60 ]; then
	while [ ! -s "$TMPDIR/ready" ]; do pause; done
	if [ "$action" = signal ]; then
		kill -TERM "$PPID"
		exit 0
	fi
	if [ "$action" = finish ]; then exit 0; fi
	exit 1
fi
echo "$PPID" >"$TMPDIR/ready"
while [ -d "$TMPDIR"/*/ ]; do
	if [ -f "$TMPDIR"/*/stop ]; then
		echo "$PPID" >"$TMPDIR/stopped"
		exit 0
	fi
	pause
done
exit 1
EOF
chmod +x "$tmp/bin/sleep"
for action in signal error; do
	work=$tmp/work/$action
	mkdir "$work"
	if TMPDIR="$work" PATH="$tmp/bin:$PATH" action="$action" sh "$script" sample \
		--cgroup "$sample_slice" --seconds 60 --out "$tmp/interrupted" -- true; then
		fail "sample succeeded after $action"
	fi
	[ -s "$work/stopped" ] || fail "worker never saw stop on $action"
	if kill -0 "$(cat "$work/stopped")" 2>/dev/null; then fail "worker survived $action"; fi
	[ ! -d "$work"/*/ ] || fail "sample left its directory on $action"
done

# The probe ignores TERM but eventually returns so the test itself is bounded.
failures=''
stuck='trap "" TERM; echo ready >"$TMPDIR/ready"; /bin/sleep 10; echo late >"$TMPDIR/late"'
for action in finish signal; do
	work=$tmp/work/stuck-$action
	mkdir "$work"
	status=0
	TMPDIR="$work" PATH="$tmp/bin:$PATH" action="$action" sh "$script" sample \
		--cgroup "$sample_slice" --seconds 60 --out "$tmp/stuck" -- "$stuck" || status=$?
	[ -s "$work/ready" ] || fail "stuck probe never started on $action"
	[ ! -e "$work/late" ] || failures="$failures stuck-$action"
	[ ! -d "$work"/*/ ] || fail "sample left its directory with a stuck probe on $action"
	if [ "$action" = finish ]; then
		[ "$status" -eq 0 ] || fail "sample failed with a stuck probe"
		grep -qx 'probe 1 miss' "$tmp/stuck" || fail "sample did not record the timeout"
	else
		[ "$status" -ne 0 ] || fail "sample succeeded after signal with a stuck probe"
	fi
done

# A 60 s sample with 20 echoes.
write() {
	file=$1 used=$2 slow=$3 extra=$4
	{
		echo "cputime before 1000"
		echo "cputime after $((1000 + used))"
		echo "elapsed 60.00"
		echo "stall 1 before 2"
		echo "stall 1 after ${5:-2}"
		echo "$first"
		n=0
		while [ "$n" -lt 18 ]; do
			n=$((n + 1))
			echo "probe 1 10000"
		done
		echo "probe 1 $slow"
		echo "probe 1 $slow"
		[ -z "$extra" ] || printf '%s\n' "$extra"
	} >"$file"
}

verdict() {
	want=$1
	write "$tmp/idle" 0 10000 "${5:-}"
	write "$tmp/busy" "$2" "$3" "$4" "${6:-2}"
	if sh "$script" cpu --limit 4 --idle "$tmp/idle" --busy "$tmp/busy" >"$tmp/verdict"; then got=pass; else got=fail; fi
	[ "$got" = "$want" ] || fail "cpu with $* is $got, want $want: $(cat "$tmp/verdict")"
}
first=$(sed -n '/^probe-id 1 /p' "$tmp/sample")
verdict pass 240000000 59000 ''
verdict pass 228000000 59000 ''
verdict pass 252000000 59000 ''
verdict fail 252240000 59000 ''
verdict fail 227760000 59000 ''
verdict pass 240000000 59960 ''
verdict fail 226000000 59000 ''
verdict fail 254000000 59000 ''
verdict fail 240000000 60000 ''
verdict fail 240000000 65184 ''
grep -Fq 'p95 change +55.184 ms' "$tmp/verdict" || fail "lost p95 precision"
verdict fail 240000000 59000 'probe 1 miss'
grep -Fq 'idle lost 0/20, busy lost 1/21' "$tmp/verdict" || fail "busy loss"
if sh "$script" cpu --limit 4 --idle "$tmp/busy" --busy "$tmp/busy" >"$tmp/verdict"; then
	fail "same input missed a lost echo"
fi
grep -Fq 'idle lost 1/21, busy lost 1/21' "$tmp/verdict" || fail "combined two readings of the same sample"
verdict fail 240000000 59000 '' 'probe 1 miss'
grep -Fq 'idle lost 1/21, busy lost 0/20' "$tmp/verdict" || fail "idle loss"
second=$(sed -n '/^probe-id 2 /p' "$tmp/sample")
idle_two="$second
probe 2 10000"
two="$idle_two
stall 2 before 0
stall 2 after 0"
verdict pass 240000000 59000 "$two" "$idle_two"
verdict fail 240000000 59000 "$two" "$idle_two
probe 3 10000"
verdict fail 240000000 59000 "$idle_two" "$idle_two"
verdict fail 240000000 59000 '' '' 3
grep -q 'FAIL  kernel log 1: 1 stall reports' "$tmp/verdict" || fail "cpu does not name the stall report: $(cat "$tmp/verdict")"

write "$tmp/busy" 240000000 59000 ''
for edit in '/^stall/d' '/^stall 1 before/d' '/^stall 1 after/d' 's/after 2$/after bad/' \
	'/^cputime before/d' 's/cputime before 1000/cputime before bad/' '/^elapsed/d' '/^probe-id/d'; do
	sed "$edit" "$tmp/busy" >"$tmp/incomplete"
	if sh "$script" cpu --limit 4 --idle "$tmp/idle" --busy "$tmp/incomplete" >"$tmp/verdict" 2>&1; then
		failures="$failures accepted-$edit"
	fi
done

# By position the increases are 35, 30 and 5 ms. Probe A gained 60 ms.
sh "$script" sample --cgroup "$sample_slice" --seconds 0.1 --out "$tmp/ordered" \
	-- 'echo A' 'echo B' 'echo C'
sed '/^probe /d' "$tmp/ordered" >"$tmp/idle"
printf 'probe 1 10000\nprobe 2 40000\nprobe 3 15000\n' >>"$tmp/idle"
for order in matched swapped; do
	set -- 'echo A' 'echo B' 'echo C'
	if [ "$order" = swapped ]; then set -- 'echo B' 'echo A' 'echo C'; fi
	sh "$script" sample --cgroup "$sample_slice" --seconds 0.1 --out "$tmp/$order" \
		--stall 'echo boot' --stall 'echo boot' --stall 'echo boot' -- "$@"
	sed '/^probe /d; /^cputime /d; /^elapsed /d' "$tmp/$order" >"$tmp/busy"
	printf 'cputime before 0\ncputime after 240000000\nelapsed 60\nprobe 1 45000\nprobe 2 70000\nprobe 3 20000\n' >>"$tmp/busy"
	if sh "$script" cpu --limit 4 --idle "$tmp/idle" --busy "$tmp/busy" >"$tmp/verdict" 2>&1; then
		[ "$order" = matched ] || failures="$failures swapped-probes"
	else
		[ "$order" = swapped ] || fail "cpu rejected matched probes: $(cat "$tmp/verdict")"
	fi
done
[ -z "$failures" ] || fail "probe checks:$failures"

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
printf 'mem before max 0\nmem after max 7\nmem before oom_kill 0\nmem after oom_kill 0\nhost before oom_kill 0\nhost after oom_kill 0\n' >"$tmp/run"
for edit in 'd' '/mem before max/d' '/mem after oom_kill/d' '/host before/d' 's/oom_kill 0/oom_kill bad/'; do
	sed "$edit" "$tmp/run" >"$tmp/incomplete"
	if sh "$script" memory --run "$tmp/incomplete" >"$tmp/verdict" 2>&1; then
		fail "memory accepted $edit"
	fi
done

echo "team-limit-measure-test: ok"
