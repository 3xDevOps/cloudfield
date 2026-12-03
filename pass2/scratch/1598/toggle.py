import os, sys
p, stop = sys.argv[1], sys.argv[2]
n = 0
while not os.path.exists(stop) if n % 1000 == 0 else True:
    fd = os.open(p, os.O_CREAT | os.O_WRONLY, 0o644); os.close(fd); os.unlink(p); n += 1
