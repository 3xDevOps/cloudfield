#!/bin/bash
# as.sh <tina|admin> <cloudfield args...>: run the real CLI as that member on the
# proof run in $RUN built in $WT, and append the command and its output to $TRANSCRIPT.
who=$1
shift
out=$(mktemp)
if [ "$who" = tina ]; then
	sudo -u tina env -i HOME=/home/tina PATH=/usr/bin:/bin sh -c 'cd /home/tina && exec "$@"' sh "$WT/dist/aether" "$@" >"$out" 2>&1 </dev/null
	code=$?
else
	"$WT/.agents/skills/verify-cloudfield/control-cloudfield" cli "$RUN" -- cloudfield "$@" >"$out" 2>&1 </dev/null
	code=$?
fi
{
	printf '%s$ cloudfield' "$who"
	printf ' %q' "$@"
	printf '\n'
	cat "$out"
	printf '[exit %d]\n\n' "$code"
} | tee -a "$TRANSCRIPT"
rm -f "$out"
