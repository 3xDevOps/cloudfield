#!/bin/sh
# Machine A: starts, restarts, reads and stops the edge under test for
# `edgescale lg` on machine B. Run as root. Every command prints key=value
# lines. Settings come from /etc/edgescale.env (written by setup-a.sh):
#   EDGE_BIN    the aether-edge binary under test
#   HARNESS     the edgescale binary (seeding)
#   LISTEN      address:port the edge listens on, plain HTTP
#   TRUSTED     network of the load machine's source addresses
#   DATA_DISK   directory on the data disk that holds edge.db when disk=data
#   RSS_GUARD_KB  the edge is killed above this resident size
. /etc/edgescale.env
SHM=/dev/shm/edgescale
POP=$SHM/pop
LOG=/var/tmp/edgescale
mkdir -p "$SHM" "$LOG" "$DATA_DISK"
ulimit -n 1048576

start() {
	# $1 data dir, $2 1 to record origins (a second pair, the first retiring), $3 log file
	: >"$3"
	export AETHER_EDGE_GITHUB_CLIENT_SECRET=unused
	if [ "$2" = 1 ]; then
		export AETHER_EDGE_ORIGIN_PAIRS="https://auth2.example.test https://relay2.example.test edgescale2 /etc/edgescale-secret"
		export AETHER_EDGE_RETIRING_PAIRS="https://relay.example.test https://relay2.example.test 2027-03-01"
	fi
	setsid "$EDGE_BIN" serve --proxy-listen "$LISTEN" --trusted-proxies "$TRUSTED" --metrics-listen 127.0.0.1:9100 --data "$1" \
		--signin-origin https://auth.example.test --relay-origin https://relay.example.test --github-client-id edgescale >>"$3" 2>&1 </dev/null &
	echo $! >/run/edgescale.pid
	n=0
	until curl -fs http://127.0.0.1:9100/healthz >/dev/null 2>&1; do
		sleep 0.05
		n=$((n + 1))
		if [ $n -gt 1200 ] || ! kill -0 "$(cat /run/edgescale.pid)" 2>/dev/null; then
			echo "error=edge did not answer /healthz; see $3"
			tail -5 "$3"
			exit 1
		fi
	done
	echo UP
	rm -f /run/edgescale.guardat
	date +%s%3N >/run/edgescale.upat
	setsid sh /opt/edgescale/watch.sh "$(cat /run/edgescale.pid)" >/dev/null 2>&1 </dev/null &
}

stop_edge() {
	if [ -f /run/edgescale.pid ]; then
		kill -KILL "$(cat /run/edgescale.pid)" 2>/dev/null
		sleep 0.5
	fi
}

case "$1" in
fsync)
	d=$SHM
	[ "$2" = data ] && d=$DATA_DISK
	python3 -I /opt/edgescale/fsync.py "$d" | python3 -I -c 'import json,sys; [print("%s=%s" % kv) for kv in json.load(sys.stdin).items()]'
	;;
seed)
	if [ ! -f "$SHM/tpl/$2/edge.db" ]; then
		mkdir -p "$SHM/tpl/$2"
		chmod 700 "$SHM/tpl/$2"
		start "$SHM/tpl/$2" 0 "$LOG/seed.log" >/dev/null
		stop_edge
		"$HARNESS" seedtpl -dir "$SHM/tpl/$2" -n "$2"
	fi
	ls -l "$SHM/tpl/$2/edge.db"
	;;
populate)
	stop_edge
	rm -rf "$POP" "$DATA_DISK/edge"
	mkdir -p "$POP"
	chmod 700 "$POP"
	cp -a "$SHM/tpl/$2"/. "$POP"/ || {
		echo "error=no template for $2 servers; run seed $2"
		exit 1
	}
	start "$POP" "$3" "$LOG/edge1.log"
	;;
restart)
	# $2 kill|term, $3 data|tmpfs, $4 record
	pid=$(cat /run/edgescale.pid)
	if [ "$2" = kill ]; then kill -KILL "$pid"; else kill -TERM "$pid"; fi
	n=0
	while kill -0 "$pid" 2>/dev/null; do
		sleep 0.05
		n=$((n + 1))
		[ $n -gt 800 ] && kill -KILL "$pid"
	done
	cp "$LOG/edge1.log" "$LOG/edge1.keep.log"
	d=$POP
	if [ "$3" = data ]; then
		d=$DATA_DISK/edge
		rm -rf "$d"
		mkdir -p "$d"
		chmod 700 "$d"
		cp -a "$POP"/. "$d"/
		sync
	fi
	sleep 2
	start "$d" "$4" "$LOG/edge2.log"
	;;
stat)
	pid=$(cat /run/edgescale.pid)
	ticks=$(getconf CLK_TCK)
	if [ -d /proc/"$pid" ]; then
		hwm=$(awk '/VmHWM/ {print $2}' /proc/"$pid"/status)
		thr=$(awk '/Threads/ {print $2}' /proc/"$pid"/status)
		cpu=$(awk -v t="$ticks" '{s=$0; sub(/.*\) /, "", s); split(s, f, " "); printf "%.2f", (f[12] + f[13]) / t}' /proc/"$pid"/stat)
		echo "cpu_seconds=$cpu"
		echo "threads=$thr"
		echo "live=1"
	else
		echo "live=0"
		[ -f /run/edgescale.last ] && sed 's/^/last_/' /run/edgescale.last
	fi
	[ -f /run/edgescale.peak ] && . /run/edgescale.peak
	echo "peak_rss_kb=${hwm:-${PEAK_RSS_KB:-}}"
	echo "peak_fds=${PEAK_FDS:-}"
	echo "guard_killed=${GUARD_KILLED:-0}"
	echo "up_at_ms=$(cat /run/edgescale.upat)"
	[ -f /run/edgescale.guardat ] && echo "guard_at_ms=$(cat /run/edgescale.guardat)"
	curl -fs http://127.0.0.1:9100/metrics | grep '^aether_edge' | grep -v '^aether_edge_servers_by_protocol' | sed 's/^/m=/'
	for p in "context deadline exceeded" "database is locked" "enrollment refused" "directory not stored"; do
		echo "log_$(echo "$p" | tr ' ' '_')=$(grep -c "$p" "$LOG/edge2.log")"
	done
	;;
stop)
	stop_edge
	rm -rf "$POP" "$DATA_DISK/edge" /run/edgescale.peak /run/edgescale.last
	;;
*)
	echo "usage: edge-ctl.sh fsync|seed|populate|restart|stat|stop" >&2
	exit 2
	;;
esac
