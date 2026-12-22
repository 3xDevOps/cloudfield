#!/bin/sh
set -eu

image=$1
tested=$(docker image inspect --format '{{.Id}}' "$image")
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

for attempt in 1 2 3; do
	status=0
	if [ "$attempt" -eq 1 ]; then
		docker push "$image" 2>"$work/err" || status=$?
	else
		echo "Retrying docker push $image after unknown blob in 10s (attempt $attempt/3)." >&2
		sleep 10
		current=$(docker image inspect --format '{{.Id}}' "$image")
		if [ "$current" != "$tested" ]; then
			echo "$image changed from $tested to $current before retry" >&2
			exit 1
		fi
		docker push "$image" >"$work/push" 2>"$work/err" || status=$?
		cat "$work/push"
	fi
	cat "$work/err" >&2
	# Docker streams layer progress on stdout and reports the error on stderr.
	if [ "$status" -ne 1 ] || ! printf 'unknown blob\n' | cmp -s - "$work/err"; then
		break
	fi
done

[ "$attempt" -gt 1 ] || exit "$status"
if [ "$attempt" -eq 2 ]; then
	echo "$image push needed 1 retry"
else
	echo "$image push needed 2 retries"
fi >>"$GITHUB_STEP_SUMMARY"
[ "$status" -eq 0 ] || exit "$status"

# The registry digest names a manifest. The local ID names the image config.
pushed=$(awk '$2 == "digest:" {print $3}' "$work/push")
remote=$(docker buildx imagetools inspect "$image" --format '{{.Manifest.Digest}}')
if [ -z "$pushed" ] || [ "$remote" != "$pushed" ]; then
	echo "$image registry digest $remote differs from push digest $pushed" >&2
	exit 1
fi
ref="${image%:*}@$remote"
docker pull "$ref"
pulled=$(docker image inspect --format '{{.Id}}' "$ref")
if [ "$pulled" != "$tested" ]; then
	echo "$ref has image ID $pulled, expected $tested" >&2
	exit 1
fi
