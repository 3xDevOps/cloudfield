// Package draftinstall defines the single command a worker terminal runs
// against a pre-provisioned executable in its standard image.
package draftinstall

import (
	"errors"
	"regexp"
	"slices"

	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

const User = "1000:1000"

var component = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.+_-]{0,127}$`)

// Command passes the approved tuple as arguments, never as shell text.
func Command(pkg, version, digest string) ([]string, error) {
	if !component.MatchString(pkg) || !component.MatchString(version) || !vmimage.ValidDigest(digest) {
		return nil, errors.New("draft install: invalid package, version or SHA-256")
	}
	return []string{"/bin/sh", "-eu", "-c", install, "draft-install", pkg, version, digest}, nil
}

// Valid rejects extra arguments and any change to the command.
func Valid(argv []string) bool {
	if len(argv) != 8 {
		return false
	}
	want, err := Command(argv[5], argv[6], argv[7])
	return err == nil && slices.Equal(argv, want)
}

// The draft has one writer. Retry after an interrupted copy removes only
// the temporary file, keeping the installed version until rename.
const install = `fail() {
	printf '%s\n' "$1" >&2
	exit 1
}
umask 022
[ "$(/usr/bin/id -u):$(/usr/bin/id -g)" = "1000:1000" ] || fail 'draft install: invalid user'
for dir in /opt /opt/cloudfield /opt/cloudfield/bundles "/opt/cloudfield/bundles/$1"; do
	[ ! -L "$dir" ] && [ -d "$dir" ] && [ "$(/usr/bin/stat -c %u:%g:%a -- "$dir")" = 0:0:755 ] ||
		fail 'draft install: invalid bundle directory'
done
src="$dir/$2"
[ ! -L "$src" ] && [ -f "$src" ] && [ -s "$src" ] && [ "$(/usr/bin/stat -c %u:%g:%a:%h -- "$src")" = 0:0:555:1 ] ||
	fail 'draft install: missing or untrusted executable'
dir=/draft
[ ! -L "$dir" ] && [ -d "$dir" ] && [ "$(/usr/bin/stat -c %d "$dir")" != "$(/usr/bin/stat -c %d /)" ] ||
	fail 'draft install: missing draft mount'
for name in opt cloudfield program bin; do
	dir="$dir/$name"
	[ ! -L "$dir" ] || fail 'draft install: linked directory'
	if [ ! -e "$dir" ]; then
		/usr/bin/mkdir -- "$dir"
	fi
	[ -d "$dir" ] && [ "$(/usr/bin/stat -c %u:%g:%a -- "$dir")" = 1000:1000:755 ] ||
		fail 'draft install: invalid program directory'
done
dst="$dir/$1"
tmp="$dir/.installing"
for file in "$tmp" "$dst"; do
	[ ! -L "$file" ] || fail 'draft install: linked program'
	if [ -e "$file" ]; then
		[ -f "$file" ] && [ "$(/usr/bin/stat -c %u:%g:%h -- "$file")" = 1000:1000:1 ] ||
			fail 'draft install: invalid program'
	fi
done
/usr/bin/rm -f -- "$tmp"
trap '/usr/bin/rm -f -- "$tmp"' EXIT
set -C
/usr/bin/cat -- "$src" > "$tmp"
sum=$(/usr/bin/sha256sum -- "$tmp")
[ "${sum%% *}" = "$3" ] || fail 'draft install: executable SHA-256 mismatch'
/usr/bin/chmod 0555 -- "$tmp"
/usr/bin/mv -fT -- "$tmp" "$dst"
`
