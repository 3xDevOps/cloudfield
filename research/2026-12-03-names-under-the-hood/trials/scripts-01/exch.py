import ctypes, os, sys, errno

libc = ctypes.CDLL(None, use_errno=True)
AT_FDCWD = -100
RENAME_EXCHANGE = 2


def exchange(a, b):
    r = libc.renameat2(AT_FDCWD, a.encode(), AT_FDCWD, b.encode(), RENAME_EXCHANGE)
    if r != 0:
        e = ctypes.get_errno()
        return "errno %d %s" % (e, errno.errorcode.get(e, "?"))
    return "ok"


def main(root):
    os.chdir(root)
    os.mkdir("aether")
    open("aether/aether.db", "w").write("data")
    fd = os.open("aether/aether.db", os.O_RDONLY)
    os.symlink("cloudfield", "cloudfield")
    try:
        os.stat("cloudfield/x")
    except OSError as e:
        print("self-referencing link, stat through it:", e.strerror)
    print("exchange dir aether with link cloudfield:", exchange("aether", "cloudfield"))
    print("aether is link ->", os.readlink("aether"), "; cloudfield is dir:", os.path.isdir("cloudfield") and not os.path.islink("cloudfield"))
    print("read through old name:", open("aether/aether.db").read())
    print("open fd still reads:", os.read(fd, 10))
    print("fd path now:", os.readlink("/proc/self/fd/%d" % fd))
    os.symlink("cloudfield.db", "cloudfield/cloudfield.db")
    print("exchange file aether.db with link cloudfield.db:", exchange("cloudfield/aether.db", "cloudfield/cloudfield.db"))
    print("aether.db ->", os.readlink("cloudfield/aether.db"))


if __name__ == "__main__":
    main(sys.argv[1])
