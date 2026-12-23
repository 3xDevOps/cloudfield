#!/bin/sh
set -eu

dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
export GITHUB_STEP_SUMMARY="$work/summary"
export PATH="$work:$PATH"

cat >docker <<'STUB'
#!/bin/sh
set -eu
case $1 in
	image)
		case $5 in
			*@sha256:*) echo "${PULLED:-tested}" ;;
			*) if [ -s calls ]; then echo "${CURRENT:-tested}"; else echo tested; fi ;;
		esac
		exit 0 ;;
	buildx)
		[ "$*" = "buildx imagetools inspect example.invalid/test:arm64 --format {{.Manifest.Digest}}" ] || exit 91
		echo "${REMOTE:-sha256:manifest}"
		exit 0 ;;
	pull)
		[ "$2" = "example.invalid/test@sha256:manifest" ] || exit 92
		echo "$2" >>pulls
		exit "${PULL_STATUS:-0}" ;;
	push) ;;
	*) exit 93 ;;
esac
echo "$*" >>calls
echo '9ac43ff39b39: Pushed'
case $(sed -n "$(wc -l <calls)p" replies) in
	ok) echo 'arm64: digest: sha256:manifest size: 3440'; exit 0 ;;
	nodigest) exit 0 ;;
	blob) echo 'unknown blob' >&2 ;;
	denied) echo 'denied' >&2; exit 17 ;;
	mixed) printf 'denied\nunknown blob\n' >&2 ;;
	other) echo 'unknown blob size' >&2 ;;
	status) echo 'unknown blob' >&2; exit 2 ;;
	*) exit 99 ;;
esac
exit 1
STUB
cat >./sleep <<'STUB'
#!/bin/sh
echo "sleep $*" >>pauses
STUB
chmod +x docker sleep

check() {
	expected=$1 attempts=$2
	pushes=$attempts
	if [ -n "${CURRENT:-}" ]; then pushes=1; fi
	shift 2
	printf '%s\n' "$@" >replies
	: >calls
	: >pauses
	: >summary
	: >pulls
	status=0
	sh "$dir/release-image-push.sh" example.invalid/test:arm64 >out 2>err || status=$?
	{
		[ "$status" -eq "$expected" ] &&
		[ "$(wc -l <calls)" -eq "$pushes" ] &&
		[ "$(sort -u calls)" = 'push example.invalid/test:arm64' ] &&
		[ "$(grep -c Pushed out)" -eq "$pushes" ] &&
		[ "$(grep -cx 'sleep 10' pauses)" -eq "$((attempts - 1))" ] &&
		[ "$(grep -c Retrying err)" -eq "$((attempts - 1))" ]
	} || {
		echo "Unexpected result for $* (exit $status)" >&2
		cat calls pauses out err >&2
		exit 1
	}
}

check 0 1 ok
[ ! -s summary ]
[ ! -s pulls ]
check 0 2 blob ok
grep -Fxq 'example.invalid/test:arm64 push needed 1 retry' summary
grep -Fxq 'example.invalid/test@sha256:manifest' pulls
check 0 3 blob blob ok
grep -Fxq 'example.invalid/test:arm64 push needed 2 retries' summary
grep -Fq 'attempt 3/3' err
check 1 3 blob blob blob ok
[ "$(grep -cx 'unknown blob' err)" -eq 3 ]
check 17 2 blob denied ok
grep -qx denied err
check 1 1 mixed ok
check 1 1 other ok
check 2 1 status ok
REMOTE=sha256:other check 1 2 blob ok
grep -q 'differs from push digest' err
[ ! -s pulls ]
PULLED=other check 1 2 blob ok
grep -q 'has image ID other, expected tested' err
PULL_STATUS=23 check 23 2 blob ok
check 1 2 blob nodigest
[ ! -s pulls ]
CURRENT=other check 1 2 blob ok
grep -q 'changed from tested to other before retry' err
