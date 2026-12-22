#!/bin/sh
set -eu

image=$1
err=$(mktemp)
trap 'rm -f "$err"' EXIT

for attempt in 1 2 3; do
	status=0
	docker push "$image" 2>"$err" || status=$?
	cat "$err" >&2
	# Docker streams layer progress on stdout and reports the error on stderr.
	if [ "$status" -ne 1 ] || [ "$attempt" -eq 3 ] || ! printf 'unknown blob\n' | cmp -s - "$err"; then
		exit "$status"
	fi
	echo "docker push $image failed with unknown blob. Retrying in 10s (attempt $((attempt + 1))/3)." >&2
	sleep 10
done
