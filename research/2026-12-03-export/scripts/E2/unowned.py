#!/usr/bin/env python3
"""Count files on the root filesystem that no dpkg package owns.

Reads names and sizes only. usage: unowned.py [--list FILE] [root ...]
"""
import glob
import os
import sys
from collections import defaultdict


def owned_paths():
    owned = set()
    for lst in glob.glob("/var/lib/dpkg/info/*.list"):
        with open(lst, encoding="utf-8", errors="replace") as f:
            for line in f:
                p = line.rstrip("\n")
                if p:
                    owned.add(canon(p))
    return owned


_dircache = {}


def canon(p):
    d, b = os.path.split(p)
    if d not in _dircache:
        _dircache[d] = os.path.realpath(d)
    return os.path.join(_dircache[d], b)


def group(p):
    parts = p.split("/")
    depth = 4 if p.startswith("/usr/local/") or p.startswith("/usr/lib/") or p.startswith("/var/lib/") or p.startswith("/var/cache/") else 3
    return "/".join(parts[:depth])


def main():
    args = sys.argv[1:]
    listfile = None
    if args and args[0] == "--list":
        listfile = args[1]
        args = args[2:]
    roots = args or ["/usr", "/opt", "/etc", "/var", "/srv", "/home", "/boot", "/media", "/mnt"]
    owned = owned_paths()
    rootdev = os.lstat("/").st_dev
    counts = defaultdict(int)
    sizes = defaultdict(int)
    total_n = total_b = owned_n = owned_b = 0
    out = open(listfile, "w") if listfile else None
    for root in roots:
        for dirpath, dirnames, filenames in os.walk(root):
            try:
                if os.lstat(dirpath).st_dev != rootdev:
                    dirnames[:] = []
                    continue
            except OSError:
                continue
            for name in filenames:
                p = os.path.join(dirpath, name)
                try:
                    st = os.lstat(p)
                except OSError:
                    continue
                if st.st_dev != rootdev:
                    continue
                size = st.st_size
                if canon(p) in owned:
                    owned_n += 1
                    owned_b += size
                    continue
                total_n += 1
                total_b += size
                g = group(p)
                counts[g] += 1
                sizes[g] += size
                if out:
                    out.write(f"{size}\t{p}\n")
    print(f"owned by a package: {owned_n} files, {owned_b} bytes")
    print(f"owned by no package: {total_n} files, {total_b} bytes")
    for g in sorted(sizes, key=lambda k: -sizes[k])[:40]:
        print(f"{sizes[g]:>14}\t{counts[g]:>7}\t{g}")


main()
