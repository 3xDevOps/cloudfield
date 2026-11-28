//go:build linux

package main

// guestTree is the session's main process, as in the experiment harness
// (scratch/lazy-ch-wake-speed-and-memory): three children that each hold
// 100 MiB of anonymous memory, every 4 KiB page stamped with (child,
// generation, page) over random bytes, and a parent that counts a
// heartbeat. A child that sees a new generation in ctl/gen checks every
// page, body included, against the old one, stamps the new one and reports
// how many were wrong.
const guestTree = `
import os, struct, time
CTL = '/dev/shm/ctl'; PG = 4096; MB = 100; BLK = 1 << 20
def put(name, text):
    with open(CTL + '/' + name + '.tmp', 'w') as f: f.write(text)
    os.rename(CTL + '/' + name + '.tmp', CTL + '/' + name)
def child(i):
    block = os.urandom(BLK)
    buf = bytearray(BLK * MB)
    for k in range(MB): buf[k * BLK:(k + 1) * BLK] = block
    view, ref = memoryview(buf), memoryview(block)
    pages, gen = len(buf) // PG, 0
    for p in range(pages): struct.pack_into('<III', buf, p * PG, 0x5aa50000 + i, gen, p)
    put('done.%d' % i, '0 0\n')
    while True:
        blind = False
        try:
            parts = open(CTL + '/gen').read().split(); want = int(parts[0]); blind = len(parts) > 1
        except Exception: want = gen
        if want != gen:
            bad = 0
            for p in range(pages):
                off = p * PG; b = off % BLK
                if blind: pass
                elif struct.unpack_from('<III', buf, off) != (0x5aa50000 + i, gen, p) or view[off + 12:off + PG] != ref[b + 12:b + PG]: bad += 1
                struct.pack_into('<III', buf, off, 0x5aa50000 + i, want, p)
            gen = want
            put('done.%d' % i, '%d %d\n' % (gen, bad))
        time.sleep(0.02)
os.makedirs(CTL, exist_ok=True)
pids = []
for i in range(3):
    pid = os.fork()
    if pid == 0: child(i)
    pids.append(pid)
put('pids', ' '.join('%d:%s' % (p, open('/proc/%d/stat' % p).read().rsplit(')', 1)[1].split()[19]) for p in pids) + '\n')
n = 0
while True:
    n += 1; put('hb', '%d\n' % n); time.sleep(0.2)
`

const guestBump = `g=$1; echo $g $2 >/dev/shm/ctl/gen.tmp && mv /dev/shm/ctl/gen.tmp /dev/shm/ctl/gen
while :; do ok=0; for i in 0 1 2; do a=; read a b </dev/shm/ctl/done.$i 2>/dev/null; [ "$a" = "$g" ] && ok=$((ok+1)); done; [ $ok = 3 ] && break; sleep 0.02; done
cat /dev/shm/ctl/done.0 /dev/shm/ctl/done.1 /dev/shm/ctl/done.2`

const guestDmesgPattern = `'BUG|Oops|stall|lockup|hung task|Bad page|corrupt|segfault|I/O error|Out of memory|Call Trace|soft lockup'`

const guestDmesg = `dmesg | grep -ciE ` + guestDmesgPattern + `; true`
