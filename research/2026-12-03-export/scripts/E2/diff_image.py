#!/usr/bin/env python3
"""Compare this root filesystem with a standard image's layer listing.

usage: diff_image.py <listing.txt> <dpkg-dir> <label> [--paths FILE]
listing.txt: lines "<layer>\t<tar -tv --numeric-owner line>", layers in order.
dpkg-dir: holds var/lib/dpkg/status and var/lib/apt/extended_states of the image.
Reads names, sizes and mtimes only.
"""
import os
import subprocess
import sys
import time
from collections import defaultdict


def parse_listing(path):
    files = {}
    with open(path, encoding="utf-8", errors="replace") as f:
        for line in f:
            layer, _, rest = line.rstrip("\n").partition("\t")
            parts = rest.split(None, 5)
            if len(parts) < 6:
                continue
            mode, _owner, size, date, tm, name = parts
            kind = mode[0]
            if kind == "l":
                name = name.split(" -> ")[0]
            elif kind == "h":
                name = name.split(" link to ")[0]
            name = "/" + name.rstrip("/")
            base = os.path.basename(name)
            if base == ".wh..wh..opq":
                d = os.path.dirname(name)
                for k in [k for k in files if k.startswith(d + "/")]:
                    del files[k]
                continue
            if base.startswith(".wh."):
                gone = os.path.join(os.path.dirname(name), base[4:])
                for k in [k for k in files if k == gone or k.startswith(gone + "/")]:
                    del files[k]
                continue
            files[name] = (kind, int(size), date + " " + tm)
    return files


def parse_status(path):
    pkgs = {}
    name = version = status = None
    with open(path, encoding="utf-8", errors="replace") as f:
        for line in f:
            if line.startswith("Package: "):
                name = line[9:].strip()
            elif line.startswith("Status: "):
                status = line[8:].strip()
            elif line.startswith("Version: "):
                version = line[9:].strip()
            elif line.strip() == "":
                if name and status and status.endswith(" installed"):
                    pkgs[name] = version
                name = version = status = None
    if name and status and status.endswith(" installed"):
        pkgs[name] = version
    return pkgs


def parse_auto(path):
    auto = set()
    name = None
    try:
        with open(path, encoding="utf-8", errors="replace") as f:
            for line in f:
                if line.startswith("Package: "):
                    name = line[9:].strip()
                elif line.startswith("Auto-Installed: 1") and name:
                    auto.add(name)
    except FileNotFoundError:
        pass
    return auto


def group(p):
    parts = p.split("/")
    depth = 4 if p.startswith(("/usr/local/", "/usr/lib/", "/usr/share/", "/var/lib/", "/var/cache/")) else 3
    return "/".join(parts[:depth])


def main():
    listing, dpkgdir, label = sys.argv[1:4]
    pathsfile = sys.argv[5] if len(sys.argv) > 5 and sys.argv[4] == "--paths" else None
    base = parse_listing(listing)
    base_files = {k: v for k, v in base.items() if v[0] != "d"}
    print(f"[{label}] image: {len(base_files)} non-directory entries, {sum(v[1] for v in base_files.values())} bytes")

    there = parse_status(os.path.join(dpkgdir, "var/lib/dpkg/status"))
    here = parse_status("/var/lib/dpkg/status")
    added = sorted(set(here) - set(there))
    removed = sorted(set(there) - set(here))
    changed = sorted(p for p in set(here) & set(there) if here[p] != there[p])
    print(f"[{label}] packages: image {len(there)}, here {len(here)}; added here {len(added)}, missing here {len(removed)}, version differs {len(changed)}")
    print("  added here:", " ".join(added))
    print("  missing here:", " ".join(removed))
    print("  version differs:", " ".join(changed))
    auto_there = parse_auto(os.path.join(dpkgdir, "var/lib/apt/extended_states"))
    auto_here = parse_auto("/var/lib/apt/extended_states")
    man_there = set(there) - auto_there
    man_here = set(here) - auto_here
    madd = sorted(man_here - man_there)
    print(f"[{label}] manual packages: image {len(man_there)}, here {len(man_here)}; manual here and not manual in image: {len(madd)}: {' '.join(madd)}")
    text = "\n".join(madd) + "\n"
    print(f"  that list as text: {len(text.encode())} bytes")
    if added:
        out = subprocess.run(["dpkg-query", "-W", "-f", "${Package}\t${Version}\t${Installed-Size}\n"] + added, capture_output=True, text=True).stdout
        print("  added packages (name, version, installed KiB):")
        for line in out.splitlines():
            print("   ", line)

    rootdev = os.lstat("/").st_dev
    stats = {"added": [0, 0], "changed": [0, 0], "same": [0, 0]}
    gsize = defaultdict(int)
    gcount = defaultdict(int)
    seen = set()
    out = open(pathsfile, "w") if pathsfile else None
    skip = ("/proc", "/sys", "/dev", "/run", "/tmp", "/root", "/workspace", "/aether-cache", "/lost+found")
    for dirpath, dirnames, filenames in os.walk("/"):
        if dirpath in skip:
            dirnames[:] = []
            continue
        dirnames[:] = [d for d in dirnames if os.lstat(os.path.join(dirpath, d)).st_dev == rootdev]
        real = os.path.realpath(dirpath)
        for name in filenames:
            p = os.path.join(dirpath, name)
            try:
                st = os.lstat(p)
            except OSError:
                continue
            if st.st_dev != rootdev:
                continue
            key = os.path.join(real, name)
            seen.add(key)
            b = base_files.get(key)
            if b is None:
                kind = "added"
            else:
                mt = time.strftime("%Y-%m-%d %H:%M", time.localtime(st.st_mtime))
                islink = os.path.islink(p)
                if islink or b[0] in "lh":
                    kind = "same" if (islink == (b[0] == "l")) or b[0] == "h" else "changed"
                elif b[1] != st.st_size or b[2] != mt:
                    kind = "changed"
                else:
                    kind = "same"
            stats[kind][0] += 1
            stats[kind][1] += st.st_size
            if kind != "same":
                g = group(key)
                gsize[g] += st.st_size
                gcount[g] += 1
                if out:
                    out.write(f"{kind}\t{st.st_size}\t{p}\n")
    deleted = [k for k in base_files if k not in seen and not k.startswith(skip)]
    for k, (n, b) in stats.items():
        print(f"[{label}] files {k}: {n} files, {b} bytes")
    print(f"[{label}] files in the image and not here: {len(deleted)}, {sum(base_files[k][1] for k in deleted)} bytes")
    dg = defaultdict(int)
    for k in deleted:
        dg[group(k)] += 1
    print("  top groups of files not here:", ", ".join(f"{g} {n}" for g, n in sorted(dg.items(), key=lambda x: -x[1])[:8]))
    print(f"[{label}] added or changed, by group (bytes, files):")
    for g in sorted(gsize, key=lambda k: -gsize[k])[:25]:
        print(f"{gsize[g]:>14}\t{gcount[g]:>7}\t{g}")
    print(f"  groups in total: {len(gsize)}")


main()
