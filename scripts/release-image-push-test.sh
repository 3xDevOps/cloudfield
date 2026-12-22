#!/bin/sh
set -eu

dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cd "$work"
export PATH="$work:$PATH"

cat >docker <<'STUB'
#!/bin/sh
set -eu
echo "$*" >>calls
echo '9ac43ff39b39: Pushed'
case $(sed -n "$(wc -l <calls)p" replies) in
	ok) exit 0 ;;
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
	shift 2
	printf '%s\n' "$@" >replies
	: >calls
	: >pauses
	status=0
	sh "$dir/release-image-push.sh" example.invalid/test:arm64 >out 2>err || status=$?
	{
		[ "$status" -eq "$expected" ] &&
		[ "$(wc -l <calls)" -eq "$attempts" ] &&
		[ "$(sort -u calls)" = 'push example.invalid/test:arm64' ] &&
		[ "$(wc -l <out)" -eq "$attempts" ] &&
		[ "$(grep -cx 'sleep 10' pauses)" -eq "$((attempts - 1))" ] &&
		[ "$(grep -c Retrying err)" -eq "$((attempts - 1))" ]
	} || {
		echo "Unexpected result for $* (exit $status)" >&2
		cat calls pauses out err >&2
		exit 1
	}
}

check 0 1 ok
check 0 2 blob ok
check 0 3 blob blob ok
grep -Fq 'attempt 3/3' err
check 1 3 blob blob blob ok
[ "$(grep -cx 'unknown blob' err)" -eq 3 ]
check 17 2 blob denied ok
grep -qx denied err
check 1 1 mixed ok
check 1 1 other ok
check 2 1 status ok
