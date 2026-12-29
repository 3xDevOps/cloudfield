#!/usr/bin/env python3
"""Report line provenance from a clean, complete checkout."""

import csv
import re
import subprocess
import sys
from collections import Counter
from pathlib import Path


def run(*args):
    return subprocess.check_output(args, text=True).splitlines()


def packages(*programs):
    template = "{{if .Module}}{{if .Module.Main}}{{.Dir}}{{end}}{{end}}"
    dirs = run("go", "list", "-deps", "-f", template, *programs)
    return {str(Path(d).resolve().relative_to(Path.cwd())) for d in dirs if d}


def main():
    if run("git", "rev-parse", "--is-shallow-repository") != ["false"]:
        sys.exit("Use a complete clone")
    if run("git", "status", "--porcelain"):
        sys.exit("Use a clean checkout")
    revision, = run("git", "rev-parse", "HEAD")
    server = packages("./cmd/cloudfield-server", "./cmd/cloudfield-edge") - packages("./cmd/cloudfield")
    out = csv.writer(sys.stdout)
    out.writerow(["group", "file", "commit", "author", "lines"])
    authors = dict(row.split("\t", 1) for row in run(
        "git", "log", "--format=%H%x09%an", revision
    ))
    for path in run("git", "ls-files", "*.go", "*.proto"):
        if path.startswith(("internal/protocol/", "internal/hostproto/", "internal/guest/guestpb/", "wire/")):
            group = "protocol"
        elif str(Path(path).parent) in server:
            group = "server"
        else:
            continue
        counts = Counter()
        for line in run("git", "blame", "--incremental", revision, "--", path):
            match = re.fullmatch(r"([0-9a-f]+) [0-9]+ [0-9]+ ([0-9]+)", line)
            if match:
                counts[match[1]] += int(match[2])
        for commit, count in counts.items():
            out.writerow([group, path, commit, authors[commit], count])


if __name__ == "__main__":
    main()
