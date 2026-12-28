#!/bin/sh
# Smoke test of a built edge image (images/edge/Dockerfile):
#
#   sh scripts/edge-image-smoke.sh <image> [<runtime>]
#
# <runtime> is the container command, docker by default; it may carry global
# options, as in "podman --storage-driver vfs". The edge runs behind a proxy
# (--proxy-listen) with fake GitHub credentials on a port published on
# 127.0.0.1, so nothing leaves this machine; curl plays the proxy. It also
# starts the regional relay command, which no TLS handshake reaches, so it
# orders no certificate. Every container and volume it creates is removed
# on exit.
set -eu

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
	echo "usage: edge-image-smoke.sh <image> [<runtime>]" >&2
	exit 2
fi
image=$1
runtime=${2:-docker}
command -v curl >/dev/null 2>&1 || { echo "edge-image-smoke: curl is not on PATH" >&2; exit 2; }

name=cloudfield-edge-smoke-$$
work=$(mktemp -d)
containers=
volumes=
cleanup() {
	for c in $containers; do
		# shellcheck disable=SC2086 # $runtime may carry options
		$runtime rm -f "$c" >/dev/null 2>&1 || true
	done
	for v in $volumes; do
		# shellcheck disable=SC2086
		$runtime volume rm -f "$v" >/dev/null 2>&1 || true
	done
	rm -rf "$work"
}
trap cleanup EXIT

rt() {
	# shellcheck disable=SC2086
	$runtime "$@"
}

fail() {
	echo "edge-image-smoke: FAIL: $*" >&2
	exit 1
}

ok() {
	echo "edge-image-smoke: ok: $*"
}

fake_secret=fake-github-client-secret-for-the-smoke-test
printf '%s\n' "$fake_secret" >"$work/github-client-secret"
chmod 0444 "$work/github-client-secret"

# 1. A fixed non-root numeric user, and no shell.
user=$(rt image inspect --format '{{.Config.User}}' "$image")
uid=${user%%:*}
case $uid in
'' | *[!0-9]*) fail "the image's user is \"$user\", not a numeric uid" ;;
0) fail "the image runs as root ($user)" ;;
esac
ok "runs as uid $uid"

for sh in /bin/sh /bin/bash /bin/ash /busybox/sh; do
	status=0
	rt run --rm --entrypoint "$sh" "$image" -c true >/dev/null 2>&1 || status=$?
	[ "$status" -eq 127 ] || fail "--entrypoint $sh exited $status, want 127 (not found)"
done
ok "no shell"

healthcheck=$(rt image inspect --format '{{json .Config.Healthcheck}}' "$image")
case $healthcheck in
*'"/usr/local/bin/cloudfield-edge","healthcheck"'*) ok "declares HEALTHCHECK cloudfield-edge healthcheck" ;;
*) fail "the image declares no cloudfield-edge healthcheck: $healthcheck" ;;
esac
entrypoint=$(rt image inspect --format '{{json .Config.Entrypoint}}' "$image")
[ "$entrypoint" = '["/usr/local/bin/cloudfield-edge"]' ] || fail "the entrypoint is $entrypoint, want [\"/usr/local/bin/cloudfield-edge\"]"
ok "entrypoint cloudfield-edge"

# Installed updaters run cloudfield-edge, so both names answer in every image.
for cmd in cloudfield-edge cloudfield-edge; do
	rt run --rm --entrypoint "/usr/local/bin/$cmd" "$image" version --json >"$work/version-$cmd" 2>&1 ||
		fail "$cmd version --json: $(cat "$work/version-$cmd")"
	ok "$cmd version --json: $(cat "$work/version-$cmd")"
done
cmp -s "$work/version-cloudfield-edge" "$work/version-cloudfield-edge" || fail "the two names print different versions"
for cmd in cloudfield-edge cloudfield-edge; do
	status=0
	rt run --rm --entrypoint "/usr/local/bin/$cmd" "$image" no-such-command >"$work/out" 2>&1 || status=$?
	if [ "$status" -ne 2 ] || ! grep -q "^$cmd: unknown command \"no-such-command\"" "$work/out"; then
		fail "$cmd no-such-command: exit $status, want 2 and a line starting $cmd: $(cat "$work/out")"
	fi
done
ok "each name says its own name in its errors"

# Released updaters grep release-check's output for "cloudfield-edge:"
# (scripts/edge-update.sh), and run it through the entrypoint.
status=0
rt run --rm "$image" release-check >"$work/out" 2>&1 || status=$?
[ "$status" -ne 0 ] || fail "release-check with no flags succeeded"
grep -q '^cloudfield-edge: ' "$work/out" || fail "release-check through the entrypoint does not start cloudfield-edge: $(cat "$work/out")"
ok "release-check through the entrypoint still starts cloudfield-edge: $(head -n 1 "$work/out")"

# 2. Without configuration it refuses to start and says why.
status=0
rt run --rm "$image" >"$work/out" 2>&1 || status=$?
if [ "$status" -ne 1 ] || ! grep -q -- '^cloudfield-edge: --signin-origin must be https://host\[:port\], not ""; set it or CLOUDFIELD_EDGE_SIGNIN_ORIGIN' "$work/out"; then
	fail "with no configuration: exit $status, want 1 naming --signin-origin: $(cat "$work/out")"
fi
ok "no configuration: $(cat "$work/out")"

# healthy <container> waits until its healthcheck --ready passes.
healthy() {
	i=0
	until rt exec "$1" /usr/local/bin/cloudfield-edge healthcheck --ready >"$work/health" 2>&1; do
		i=$((i + 1))
		if [ "$i" -ge 30 ] || [ "$(rt inspect --format '{{.State.Running}}' "$1")" != true ]; then
			fail "$1 is not healthy: $(cat "$work/health")
$(rt logs "$1" 2>&1)"
		fi
		sleep 1
	done
}

# start <container> <volume> runs the edge with GitHub-only configuration
# on a read-only root filesystem and waits until its healthcheck passes.
start() {
	containers="$containers $1"
	rt run -d --name "$1" --read-only \
		-e CLOUDFIELD_EDGE_SIGNIN_ORIGIN=https://auth.example.test \
		-e CLOUDFIELD_EDGE_RELAY_ORIGIN=https://edge.example.test \
		-e CLOUDFIELD_EDGE_PROXY_LISTEN=:8443 \
		-e CLOUDFIELD_EDGE_TRUSTED_PROXIES=10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,127.0.0.0/8,fc00::/7,::1/128 \
		-e CLOUDFIELD_EDGE_GITHUB_CLIENT_ID=fake-github-client-id \
		-e CLOUDFIELD_EDGE_GITHUB_CLIENT_SECRET_FILE=/run/secrets/github-client-secret \
		-v "$work/github-client-secret:/run/secrets/github-client-secret:ro" \
		-v "$2:/var/lib/cloudfield-edge" \
		-p 127.0.0.1::8443 \
		"$image" >/dev/null
	healthy "$1"
}

# fingerprint <container> prints the edge key's fingerprint from the
# relay origin's public metadata, sending what a proxy sends.
fingerprint() {
	addr=$(rt port "$1" 8443/tcp | head -n 1)
	code=$(curl -sS -o "$work/edge.json" -w '%{http_code}' \
		-H 'Host: edge.example.test' -H 'X-Forwarded-For: 192.0.2.10' -H 'Cloudfield-Edge-Version: 1' \
		"http://$addr/v1/edge") || fail "GET /v1/edge on $addr"
	[ "$code" = 200 ] || fail "GET /v1/edge answered $code: $(cat "$work/edge.json")"
	fp=$(sed -n 's/.*"fingerprint":"\(SHA256:[^"]*\)".*/\1/p' "$work/edge.json")
	[ -n "$fp" ] || fail "no fingerprint in $(cat "$work/edge.json")"
	printf '%s\n' "$fp"
}

# stop <container> stops it as the runtime does, with SIGTERM and a 30
# second grace period, and wants exit status 0.
stop() {
	begin=$(date +%s)
	rt stop -t 30 "$1" >/dev/null
	took=$(($(date +%s) - begin))
	code=$(rt inspect --format '{{.State.ExitCode}}' "$1")
	[ "$code" = 0 ] || fail "$1 exited $code after SIGTERM, $took s: $(rt logs "$1" 2>&1)"
	if rt logs "$1" 2>&1 | grep -qF "$fake_secret"; then
		fail "the client secret is in the log of $1"
	fi
	ok "$1 stopped on SIGTERM in ${took}s with status 0"
}

volumes="$name-a $name-b $name-r"
rt volume create "$name-a" >/dev/null
rt volume create "$name-b" >/dev/null
rt volume create "$name-r" >/dev/null

# 3. GitHub-only configuration starts, passes its healthcheck and stops
# cleanly; the signing key outlives the container with its volume.
start "$name-1" "$name-a"
ok "GitHub-only configuration is healthy"
for cmd in cloudfield-edge cloudfield-edge; do
	rt exec "$name-1" "/usr/local/bin/$cmd" healthcheck --ready --json >"$work/out" 2>&1 ||
		fail "$cmd healthcheck --ready --json in a running edge: $(cat "$work/out")"
done
ok "both names pass healthcheck --ready --json in a running edge"
first=$(fingerprint "$name-1")
stop "$name-1"
rt rm "$name-1" >/dev/null

start "$name-2" "$name-a"
second=$(fingerprint "$name-2")
stop "$name-2"
[ "$second" = "$first" ] || fail "same volume, new container: fingerprint $second, want $first"
ok "same volume keeps the edge key $first"

start "$name-3" "$name-b"
third=$(fingerprint "$name-3")
stop "$name-3"
[ "$third" != "$first" ] || fail "a new volume kept the edge key $first"
ok "a new volume makes a new edge key $third"

# 4. A running edge backs up through docker exec, refuses a restore, and a
# restore into the stopped edge's volume keeps its edge key.
start "$name-4" "$name-a"
rt exec "$name-4" /usr/local/bin/cloudfield-edge backup - >"$work/streamed.db" 2>"$work/out" ||
	fail "backup - in a running edge: $(cat "$work/out")"
[ "$(head -c 15 "$work/streamed.db")" = "SQLite format 3" ] || fail "backup - wrote no SQLite database"
ok "backup - from a running edge: $(cat "$work/out")"
rt exec "$name-4" cloudfield-edge backup - >"$work/old-name.db" 2>"$work/out" ||
	fail "cloudfield-edge backup - in a running edge, as an installed updater runs it: $(cat "$work/out")"
[ "$(head -c 15 "$work/old-name.db")" = "SQLite format 3" ] || fail "cloudfield-edge backup - wrote no SQLite database"
ok "cloudfield-edge backup - from a running edge, by name from the PATH"
rt exec "$name-4" /usr/local/bin/cloudfield-edge backup /var/lib/cloudfield-edge/backups/smoke.db >"$work/out" 2>&1 ||
	fail "backup to a file in a running edge: $(cat "$work/out")"
status=0
rt exec "$name-4" /usr/local/bin/cloudfield-edge restore /var/lib/cloudfield-edge/backups/smoke.db >"$work/out" 2>&1 || status=$?
if [ "$status" -ne 1 ] || ! grep -q 'stop it first' "$work/out"; then
	fail "restore in a running edge: exit $status, want 1 and a refusal: $(cat "$work/out")"
fi
ok "restore in a running edge is refused: $(cat "$work/out")"
stop "$name-4"
rt cp "$work/streamed.db" "$name-4:/var/lib/cloudfield-edge/streamed.db"
rt run --rm --read-only -v "$name-a:/var/lib/cloudfield-edge" "$image" restore /var/lib/cloudfield-edge/streamed.db >"$work/out" 2>&1 ||
	fail "restore into a stopped edge's volume: $(cat "$work/out")"
ok "restore into a stopped edge's volume: $(cat "$work/out")"
rt rm "$name-4" >/dev/null

start "$name-5" "$name-a"
fifth=$(fingerprint "$name-5")
stop "$name-5"
[ "$fifth" = "$first" ] || fail "after a restore: fingerprint $fifth, want $first"
ok "a restore keeps the edge key $first"

# 5. The regional relay names what it lacks, refuses the edge's volume,
# and with a volume of its own ends TLS on :8443, passes its healthcheck
# and stops cleanly. It takes the passes of the edge above, whose key the
# last fingerprint call left in edge.json.
status=0
rt run --rm "$image" relay >"$work/out" 2>&1 || status=$?
if [ "$status" -ne 1 ] || ! grep -q -- '--regional-origin must be https://host\[:port\], not ""; set it or CLOUDFIELD_EDGE_REGIONAL_ORIGIN' "$work/out"; then
	fail "relay with no configuration: exit $status, want 1 naming --regional-origin: $(cat "$work/out")"
fi
ok "relay with no configuration: $(cat "$work/out")"

key=$(sed -n 's/.*"key":"\([^"]*\)".*/\1/p' "$work/edge.json")
[ -n "$key" ] || fail "no key in $(cat "$work/edge.json")"

# relay <volume> [<run option>...] runs the relay on volume.
relay() {
	volume=$1
	shift
	rt run --read-only "$@" \
		-e CLOUDFIELD_EDGE_REGIONAL_ORIGIN=https://relay.example.test \
		-e CLOUDFIELD_EDGE_PUBLIC_KEY="$key" \
		-e CLOUDFIELD_EDGE_LISTEN=:8443 \
		-v "$volume:/var/lib/cloudfield-edge" \
		"$image" relay
}

status=0
relay "$name-a" --rm >"$work/out" 2>&1 || status=$?
if [ "$status" -ne 1 ] || ! grep -q 'holds edge.db, a file of the edge' "$work/out"; then
	fail "relay on the edge's volume: exit $status, want 1 naming edge.db: $(cat "$work/out")"
fi
ok "relay on the edge's volume is refused: $(cat "$work/out")"

containers="$containers $name-6"
relay "$name-r" -d --name "$name-6" >/dev/null
healthy "$name-6"
ok "the relay is healthy"
stop "$name-6"
