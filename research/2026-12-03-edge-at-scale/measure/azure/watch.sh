#!/bin/sh
# Watches the edge process $1 once a second: peak open descriptors and resident
# size into /run/edgescale.peak, and kills it above RSS_GUARD_KB so a storm that
# never ends cannot take the machine down. Writes only while $1 is the pid in
# /run/edgescale.pid.
. /etc/edgescale.env
pid=$1
peak_fds=0
peak_rss=0
guard=0
while kill -0 "$pid" 2>/dev/null; do
	rss=$(awk '/VmHWM/ {print $2}' /proc/"$pid"/status 2>/dev/null)
	fds=$(ls /proc/"$pid"/fd 2>/dev/null | wc -l)
	[ "${rss:-0}" -gt "$peak_rss" ] && peak_rss=$rss
	[ "$fds" -gt "$peak_fds" ] && peak_fds=$fds
	if [ "${rss:-0}" -gt "$RSS_GUARD_KB" ]; then
		guard=1
		[ -f /run/edgescale.guardat ] || date +%s%3N >/run/edgescale.guardat
		kill -KILL "$pid"
	fi
	if [ "$(cat /run/edgescale.pid)" = "$pid" ]; then
		printf 'PEAK_RSS_KB=%s\nPEAK_FDS=%s\nGUARD_KILLED=%s\n' "$peak_rss" "$peak_fds" "$guard" >/run/edgescale.peak
	fi
	sleep 1
done
