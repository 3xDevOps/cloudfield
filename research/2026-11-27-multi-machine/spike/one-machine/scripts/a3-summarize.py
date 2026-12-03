#!/usr/bin/env python3
# A3. Runs anywhere with python3 (python3 -I a3-summarize.py <trace> <home>).
# Reads one strace file written by a3-trace.sh (strace -f -tt -y) and prints,
# per file under <home> (the agent's scratch home, its installed binary
# excluded), the ordered calls that changed or locked it: open with its
# flags, writes (consecutive writes to one descriptor collapsed into a count
# and a byte total), truncate, fsync, flock/fcntl locks, rename, link,
# unlink, mkdir/rmdir, chmod, close after a write. Opens for reading only
# and stat-like calls are left out.
import re
import sys
from collections import OrderedDict

trace, home = sys.argv[1], sys.argv[2].rstrip("/")
line_re = re.compile(r"^(\d+)\s+(\d\d:\d\d:\d\d\.\d+)\s+(\w+)\((.*)$")
fdpath_re = re.compile(r"(-?\d+)<([^>]*)>")
str_re = re.compile(r'"((?:[^"\\]|\\.)*)"')

events = OrderedDict()
pending = {}  # (pid, fd) -> [path, count, bytes, t_first]
written = set()


def keep(p):
    return p.startswith(home + "/") and "/.local/share/claude/versions" not in p and "/.local/bin/" not in p


def short(p):
    return "~" + p[len(home):]


def add(path, t, text):
    events.setdefault(path, []).append("%s %s" % (t, text))


def flush(pid, fd):
    k = (pid, fd)
    if k in pending:
        path, n, b, t = pending.pop(k)
        add(path, t, "write x%d %d bytes (pid %s)" % (n, b, pid))
        written.add(k)


unfinished = {}
resumed_re = re.compile(r"^(\d+)\s+(\d\d:\d\d:\d\d\.\d+)\s+<\.\.\. (\w+) resumed>(.*)$")


def lines():
    # strace -f splits a call interrupted by another thread into
    # "<unfinished ...>" and "<... call resumed>"; join them.
    for raw in open(trace, errors="replace"):
        raw = raw.rstrip("\n")
        if raw.endswith(" <unfinished ...>"):
            pid = raw.split(None, 1)[0]
            unfinished[pid] = raw[: -len(" <unfinished ...>")]
            continue
        r = resumed_re.match(raw)
        if r:
            head = unfinished.pop(r.group(1), None)
            if head is None:
                continue
            yield head + r.group(4)
            continue
        yield raw


for raw in lines():
    m = line_re.match(raw)
    if not m:
        continue
    pid, t, call, rest = m.groups()
    t = t[:12]
    res = rest.rsplit(" = ", 1)[-1].strip() if " = " in rest else "?"
    ok = not res.startswith("-1")
    if call in ("write", "pwrite64", "writev", "pwritev", "pwritev2"):
        fm = fdpath_re.match(rest)
        if not fm or not keep(fm.group(2)) or not ok:
            continue
        fd, path = fm.group(1), fm.group(2)
        nbytes = int(re.match(r"-?\d+", res).group(0)) if re.match(r"-?\d+", res) else 0
        k = (pid, fd)
        if k in pending and pending[k][0] == path:
            pending[k][1] += 1
            pending[k][2] += nbytes
        else:
            flush(pid, fd)
            pending[k] = [path, 1, nbytes, t]
        continue
    if call == "close":
        fm = fdpath_re.match(rest)
        if fm and keep(fm.group(2)):
            k = (pid, fm.group(1))
            wrote = k in pending or k in written
            flush(pid, fm.group(1))
            if wrote:
                add(fm.group(2), t, "close")
                written.discard(k)
        continue
    if call in ("fsync", "fdatasync", "ftruncate", "flock", "fcntl", "fchmod", "sync_file_range"):
        fm = fdpath_re.match(rest)
        if not fm or not keep(fm.group(2)):
            continue
        if call == "fcntl" and not re.search(r"F_(SET|GET)LK|F_OFD", rest):
            continue
        flush(pid, fm.group(1))
        args = rest.split(", ", 1)[1].rsplit(")", 1)[0] if ", " in rest else ""
        add(fm.group(2), t, "%s(%s) = %s" % (call, args[:60], res[:40]))
        continue
    paths = [s for s in str_re.findall(rest) if s.startswith("/")]
    dirs = [d for _, d in fdpath_re.findall(rest.split(" = ")[0])]
    rel = [s for s in str_re.findall(rest) if not s.startswith("/")]
    if not paths and dirs and rel:
        paths = [dirs[0].rstrip("/") + "/" + r for r in rel[:2]]
    if not paths or not any(keep(p) for p in paths):
        continue
    if call in ("open", "openat", "creat"):
        flags = re.search(r"(O_[A-Z_|]+)", rest)
        flags = flags.group(1) if flags else ""
        if call != "creat" and not re.search(r"O_WRONLY|O_RDWR|O_CREAT|O_TRUNC", flags):
            continue
        add(paths[0], t, "%s %s = %s" % (call, flags, res[:60].split("<")[0]))
    elif call in ("rename", "renameat", "renameat2", "link", "linkat", "symlink", "symlinkat"):
        tgt = paths[1] if len(paths) > 1 else "?"
        flagm = re.search(r"RENAME_\w+", rest)
        text = "%s %s -> %s%s = %s" % (call, short(paths[0]), short(tgt), " " + flagm.group(0) if flagm else "", res[:40])
        add(tgt if keep(tgt) else paths[0], t, text)
        if keep(paths[0]) and keep(tgt) and tgt != paths[0]:
            add(paths[0], t, text)
    elif call in ("unlink", "unlinkat", "mkdir", "mkdirat", "rmdir", "truncate", "chmod", "fchmodat"):
        add(paths[0], t, "%s = %s" % (call, res[:40]))

for k in list(pending):
    flush(*k)
for path, evs in events.items():
    print(short(path))
    for e in sorted(evs, key=lambda s: s.split(" ", 1)[0]):
        print("   " + e)
