#!/usr/bin/env python3
"""Measure the home's configuration by allow list.

Applies the path rules `cloudfield config push` applies (internal/profile/scan.go
configIgnores, internal/profile/profile.go deniedBasename, cmd/aether/config.go
configPolicyReason): credential basenames, *.pem, .env, .env.*, runtime and
history paths, symlinks, special files, files over 64 MiB,
.aether-profile-ignore. The secret scanner is NOT applied here.
Prints counts and sizes only. Writes the NUL-separated list of included files.

usage: home_config.py <home> <list-out>
"""
import fnmatch
import os
import stat
import sys
from collections import defaultdict

EXTRA_DENIED = [".credentials.json", "credentials.json", "credentials", ".claude.json",
                "auth.json", "keychain", "token.json", "tokens.json", "oauth.json",
                "agent.db", "agent.db-wal", "agent.db-shm"]
HARNESS = {
    "claude": (".claude", [".credentials.json", "credentials", ".claude.json"],
               ["projects/", "shell-snapshots/", "statsig/", "todos/", "file-history/", "history.jsonl", "daemon/",
                "transcripts/", "sessions/", "session-env/", "cache/", "backups/",
                "plugins/cache/", "plugins/marketplaces/", "plugins/synced/", "skills/synced/"]),
    "codex": (".codex", ["auth.json", "keychain", "token.json"],
              ["tmp/", ".tmp/", "sessions/", "history.jsonl", "cache/", "log/", "shell_snapshots/",
               "plugins/cache/", "skills/.system/", "*.sqlite", "*.sqlite-shm", "*.sqlite-wal"]),
    "pi": (".pi", ["auth.json", "oauth.json"], ["agent/sessions/", "agent/tmp/"]),
    "omp": (".omp", ["agent.db", "agent.db-wal", "agent.db-shm"],
            ["agent/sessions/", "agent/terminal-sessions/", "agent/cache/",
             "agent/history.db", "agent/history.db-shm", "agent/history.db-wal",
             "agent/models.db", "agent/models.db-shm", "agent/models.db-wal",
             "stats.db", "stats.db-shm", "stats.db-wal", "natives/", "cache/", "logs/", "run/", "collab/",
             "puppeteer/", "webcache/", "agent/blobs/", "wt/", "remote-host/", "ssh-control/"]),
    "opencode": (".config/opencode", ["auth.json", "token.json", "tokens.json"], ["node_modules/", ".git/"]),
}
DOTFILES = [".gitconfig", ".bashrc", ".profile", ".bash_profile", ".bash_aliases", ".bash_logout", ".inputrc",
            ".vimrc", ".tmux.conf", ".zshrc", ".zprofile", ".editorconfig", ".gitignore_global",
            ".config/git/config", ".config/git/ignore", ".config/go/env", ".config/gh/config.yml",
            ".config/starship.toml", ".ssh/aether_signing.pub"]
MAX_FILE = 64 << 20


def denied_basename(rel, deny):
    for comp in rel.split("/"):
        low = comp.lower()
        if low.endswith(".pem") or low == ".env" or low.startswith(".env."):
            return True
        if low in EXTRA_DENIED or low in [d.lower() for d in deny]:
            return True
    return False


def ignored(patterns, rel):
    for pat in patterns:
        pat = pat.rstrip("/")
        prefix = rel
        while prefix not in (".", "/", ""):
            if fnmatch.fnmatchcase(prefix, pat) and prefix.count("/") == pat.count("/"):
                return True
            prefix = os.path.dirname(prefix)
    return False


def is_text(path):
    try:
        with open(path, "rb") as f:
            return b"\0" not in f.read(8192)
    except OSError:
        return False


def main():
    home, listout = sys.argv[1], sys.argv[2]
    included = []
    grand = defaultdict(lambda: [0, 0])
    for name, (root, deny, ignores) in HARNESS.items():
        base = os.path.join(home, root)
        if not os.path.isdir(base):
            print(f"{name}: {root} does not exist")
            continue
        reasons = defaultdict(lambda: [0, 0])
        topsize = defaultdict(int)
        for dirpath, dirnames, filenames in os.walk(base):
            rel_dir = os.path.relpath(dirpath, base)
            keep = []
            for d in dirnames:
                rel = d if rel_dir == "." else rel_dir + "/" + d
                full = os.path.join(dirpath, d)
                if os.path.islink(full):
                    reasons["symlink"][0] += 1
                elif ignored(ignores, rel):
                    reasons["runtime or history path (directory, not walked)"][0] += 1
                elif denied_basename(rel, deny):
                    reasons["credential (directory, not walked)"][0] += 1
                else:
                    keep.append(d)
            dirnames[:] = keep
            for fn in filenames:
                rel = fn if rel_dir == "." else rel_dir + "/" + fn
                full = os.path.join(dirpath, fn)
                try:
                    st = os.lstat(full)
                except OSError:
                    continue
                if denied_basename(rel, deny):
                    r = "credential"
                elif rel == ".aether-profile-ignore":
                    r = "profile ignore file"
                elif ignored(ignores, rel):
                    r = "runtime or history path"
                elif stat.S_ISLNK(st.st_mode):
                    r = "symlink"
                elif not stat.S_ISREG(st.st_mode):
                    r = "special file"
                elif st.st_size > MAX_FILE:
                    r = "over 64 MiB"
                elif not is_text(full):
                    r = "included, binary"
                else:
                    r = "included, text"
                reasons[r][0] += 1
                reasons[r][1] += st.st_size
                if r.startswith("included"):
                    grand[r][0] += 1
                    grand[r][1] += st.st_size
                    topsize[rel.split("/")[0]] += st.st_size
                    if r == "included, text":
                        included.append(full)
        print(f"{name}: ~/{root}")
        for r in sorted(reasons):
            print(f"  {r}: {reasons[r][0]} entries, {reasons[r][1]} bytes")
        tops = sorted(topsize.items(), key=lambda x: -x[1])[:6]
        print("  largest included first-level entries (bytes):", ", ".join(f"{k} {v}" for k, v in tops))
    print("dotfiles on the allow list (present: bytes):")
    dn = db = 0
    for d in DOTFILES:
        full = os.path.join(home, d)
        if os.path.isfile(full) and not os.path.islink(full):
            size = os.lstat(full).st_size
            dn += 1
            db += size
            included.append(full)
            print(f"  {d}: {size}")
    print(f"  dotfiles total: {dn} files, {db} bytes")
    for r in sorted(grand):
        print(f"agent config {r}: {grand[r][0]} files, {grand[r][1]} bytes")
    print(f"allow-listed text set: {len(included)} files, {sum(os.lstat(p).st_size for p in included)} bytes")
    with open(listout, "wb") as f:
        for p in included:
            f.write(os.fsencode(p) + b"\0")

    print("Claude Code memory files (sizes only):")
    import glob
    mem = glob.glob(os.path.join(home, ".claude/projects/*/memory/*.md"))
    print(f"  ~/.claude/projects/*/memory/*.md: {len(mem)} files, {sum(os.lstat(p).st_size for p in mem)} bytes, in {len({os.path.dirname(p) for p in mem})} project directories")
    sizes = sorted(os.lstat(p).st_size for p in mem)
    if sizes:
        print(f"  smallest {sizes[0]}, median {sizes[len(sizes)//2]}, largest {sizes[-1]} bytes")
    for extra in (".claude/CLAUDE.md", ".claude/settings.json", ".claude/settings.local.json", ".codex/AGENTS.md", ".codex/config.toml"):
        full = os.path.join(home, extra)
        print(f"  ~/{extra}: {os.lstat(full).st_size if os.path.lexists(full) else 'absent'}")
    for d in (".claude/skills", ".claude/commands", ".claude/agents", ".claude/hooks", ".claude/plugins", ".claude/memory", ".codex/memories", ".codex/skills", ".codex/prompts"):
        full = os.path.join(home, d)
        if os.path.isdir(full):
            n = b = 0
            for dp, dns, fns in os.walk(full):
                for fn in fns:
                    try:
                        st = os.lstat(os.path.join(dp, fn))
                    except OSError:
                        continue
                    n += 1
                    b += st.st_size
            print(f"  ~/{d}: {n} files, {b} bytes")
        else:
            print(f"  ~/{d}: absent")


main()
