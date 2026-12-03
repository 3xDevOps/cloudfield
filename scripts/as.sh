#!/bin/bash
# as.sh <sam|bob|sue> <cloudfield args...>: run the real CLI as that member on the
# proof run in $RUN built in $WT, and append the command and its output to $TRANSCRIPT.
# sam is the helper's first member; bob and sue are Unix users with their own homes.
who=$1
shift
out=$(mktemp)
if [ "$who" = sam ]; then
	"$WT/.agents/skills/verify-cloudfield/control-cloudfield" cli "$RUN" -- cloudfield "$@" >"$out" 2>&1 </dev/null
	code=$?
else
	sudo -n -u "$who" env -i HOME="/home/$who" PATH=/usr/bin:/bin AETHER_NO_UPDATE_CHECK=1 TERM=dumb \
		sh -c 'cd "$HOME" && exec "$@"' sh "$WT/dist/aether" "$@" >"$out" 2>&1 </dev/null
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
