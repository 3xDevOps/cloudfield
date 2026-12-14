#!/bin/sh
# Model-checks QuestionAnswers.tla with TLC, one worker. The argument picks
# the Broken value; without one it checks the code as it is ("none").
set -eu
here=$(cd "$(dirname "$0")" && pwd)
broken=${1:-none}
case $broken in
none | noVersionGuard | noStateGuard | sweeperNamesMember | silentMailConflict | replayNeedsInput | reasonOnEveryClose) ;;
*)
	echo "check.sh: unknown variant $broken" >&2
	exit 2
	;;
esac
if [ -z "${TLA2TOOLS:-}" ]; then
	echo "check.sh: set TLA2TOOLS to the path of tla2tools.jar, and JAVA to a Java 11 or later binary unless java is on PATH; the statechart skill says how to get both" >&2
	exit 2
fi
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
cp "$here/QuestionAnswers.tla" "$dir/"
sed "s/^  Broken = .*/  Broken = \"$broken\"/" "$here/QuestionAnswers.cfg" >"$dir/QuestionAnswers.cfg"
cd "$dir"
"${JAVA:-java}" -XX:+UseParallelGC -cp "$TLA2TOOLS" tlc2.TLC -workers 1 -metadir "$dir/states" \
	-config QuestionAnswers.cfg QuestionAnswers.tla
