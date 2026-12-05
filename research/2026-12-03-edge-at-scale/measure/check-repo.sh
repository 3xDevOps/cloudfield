#!/bin/sh
# Shows that the repository's own build and vet pass and do not see the
# harness, and that nothing outside research/ changed.
here=$(cd "$(dirname "$0")" && pwd)
cd "$here/../../.." || exit 1
echo "go list ./... lines naming research: $(go list ./... 2>/dev/null | grep -c research)"
go build -p 2 ./... && echo "go build ./...: ok"
go vet -p 2 ./... && echo "go vet ./...: ok"
echo "gofmt -l measure: [$(gofmt -l "$here")]"
echo "git status outside research/:"
git status --porcelain | grep -v '^?? research/' || echo "(none)"
