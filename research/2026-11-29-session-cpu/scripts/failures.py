#!/usr/bin/env python3
"""Which tests failed in each `go test -json` log, and whether runs agree.

usage: failures.py <log>...

Prints, per log, the failing packages and top-level tests, then whether
every log has the same set.
"""
import json
import os
import sys

sets = {}
for path in sys.argv[1:]:
    failed = set()
    with open(path) as f:
        for line in f:
            if not line.startswith("{"):
                continue
            e = json.loads(line)
            if e.get("Action") != "fail":
                continue
            pkg = e["Package"].replace("github.com/3xDevOps/cloudfield/", "")
            test = e.get("Test", "")
            if "/" in test:
                continue
            failed.add(f"{pkg} {test}".strip())
    sets[os.path.basename(path).removesuffix(".log")] = failed

names = list(sets)
for name in names:
    print(f"## {name}: {len(sets[name])} failing entries")
    for entry in sorted(sets[name]):
        print(f"- {entry}")
    print()
first = sets[names[0]]
for name in names[1:]:
    if sets[name] == first:
        print(f"{name}: same failures as {names[0]}")
    else:
        print(f"{name}: differs from {names[0]}: only here {sorted(sets[name] - first)}; missing here {sorted(first - sets[name])}")
