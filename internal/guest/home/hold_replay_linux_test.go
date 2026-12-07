package home

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// holdCase replays what the guest kernel sent the helper for one program's
// syscalls, as recorded on a session VM, one step a line:
//
//	<request> [= ERRNO] [=> SIZE] -> <what the service receives> | <host file>
//
// A request is its method, handle or NONE, the open flags at a handle's
// first mention, "1" for the pinned file, and what it sets. "= ERRNO" is
// the answer the request must get, else 0; "=> SIZE" the size the kernel
// must be answered. The service's calls are "; "-separated, Lookups left
// out. The host file is "old" (300 bytes), "old[k:]", "empty", "new" (the
// file a step "replace" put there), or "x*n", n bytes x, "nul" for a zero
// byte, joined by spaces. The k-th Write writes its len bytes of the k-th
// letter. A step "restore" stands for a save and restore of the VM,
// "restore old" onto a service without WriteCut; "reserve low" and
// "reserve high" move the data filesystem's free space below and above its
// reserve; "replace" renames another file of 300 bytes over the host file
// from outside the VM.
type holdCase struct {
	name, record string
	steps        []string
}

var holdCases = []holdCase{{
	name: "open(O_WRONLY|O_TRUNC), write, close", record: "b-trunc-pinned-r1, o-trunc-pinned-r1",
	steps: []string{
		"Open h3 0o100001 1 -> Open h3 | old",
		"Setattr NONE 1 size=0 => 0 -> Getattr NONE | old",
		"Getattr NONE 1 => 0 -> Getattr NONE | old",
		"Write h3 1 len=33 -> WriteCut h3 len=33 | a*33",
		"Release h3 -> Release h3 | a*33",
	},
}, {
	name: "open(O_WRONLY|O_TRUNC), killed before its write", record: "b-trunc-pinned-r1, to the Setattr",
	steps: []string{
		"Open h3 0o100001 1 -> Open h3 | old",
		"Setattr NONE 1 size=0 => 0 -> Getattr NONE | old",
		"Release h3 -> Release h3 | old",
		"Getattr NONE 1 => 300 -> Getattr NONE | old",
	},
}, {
	name: "Claude Code's rewrite, shorter", record: "b-ftrunc-pinned-r1, b-fchmod-pinned-r1, b-fsync-pinned-r1",
	steps: []string{
		"Open h9 0o100001 1 -> Open h9 | old",
		"Getattr h9 1 => 300 -> Getattr h9 | old",
		"Setattr h9 1 size=0 => 0 -> Getattr h9 | old",
		"Write h9 1 len=100 -> WriteCut h9 len=100 | a*100",
		"Setattr NONE 1 mode=384 => 100 -> Setattr NONE mode=384 | a*100",
		"Fsync h9 1 -> Fsync h9 | a*100",
		"Release h9 -> Release h9 | a*100",
	},
}, {
	name: "Claude Code's rewrite, longer", record: "b-ftrunc-pinned-r1, b-fchmod-pinned-r1, b-fsync-pinned-r1",
	steps: []string{
		"Open h9 0o100001 1 -> Open h9 | old",
		"Getattr h9 1 => 300 -> Getattr h9 | old",
		"Setattr h9 1 size=0 => 0 -> Getattr h9 | old",
		"Write h9 1 len=500 -> WriteCut h9 len=500 | a*500",
		"Setattr NONE 1 mode=384 => 500 -> Setattr NONE mode=384 | a*500",
		"Fsync h9 1 -> Fsync h9 | a*500",
		"Release h9 -> Release h9 | a*500",
	},
}, {
	name: "a rewrite in two writes", record: "b-ftrunc-pinned-r1, written twice",
	steps: []string{
		"Open h9 0o100001 1 -> Open h9 | old",
		"Setattr h9 1 size=0 => 0 -> Getattr h9 | old",
		"Write h9 1 len=10 -> WriteCut h9 len=10 | a*10",
		"Write h9 1 off=10 len=5 -> Write h9 off=10 len=5 | a*10 b*5",
		"Release h9 -> Release h9 | a*10 b*5",
	},
}, {
	name: "a first write not at offset 0", record: "b-ftrunc-pinned-r1, written at 5",
	steps: []string{
		"Open h9 0o100001 1 -> Open h9 | old",
		"Setattr h9 1 size=0 => 0 -> Getattr h9 | old",
		"Write h9 1 off=5 len=10 -> Getattr h9; Setattr h9 size=0; Write h9 off=5 len=10 | nul*5 a*10",
		"Release h9 -> Release h9 | nul*5 a*10",
	},
}, {
	name: "open(O_WRONLY|O_APPEND), truncate, write, close", record: "b-append-pinned-r1, b-trunc-pinned-r1",
	steps: []string{
		"Open h19 0o102001 1 -> Open h19 | old",
		"Setattr NONE 1 size=0 => 0 -> Setattr NONE size=0 | empty",
		"Setattr h19 1 size=0 => 0 -> Setattr h19 size=0 | empty",
		"Write h19 1 len=34 -> Write h19 len=34 | a*34",
		"Release h19 -> Release h19 | a*34",
	},
}, {
	name: "a size other than 0 while held", record: "b-ftrunc-pinned-r1, then a second ftruncate",
	steps: []string{
		"Open h9 0o100001 1 -> Open h9 | old",
		"Setattr h9 1 size=0 => 0 -> Getattr h9 | old",
		"Setattr h9 1 size=10 => 10 -> Getattr h9; Setattr h9 size=0; Setattr h9 size=10 | nul*10",
		"Release h9 -> Release h9 | nul*10",
	},
}, {
	name: "a truncate to 0 again after a size other than 0", record: "b-ftrunc-pinned-r1, then two more ftruncates",
	steps: []string{
		"Open h9 0o100001 1 -> Open h9 | old",
		"Setattr h9 1 size=0 => 0 -> Getattr h9 | old",
		"Setattr h9 1 size=10 => 10 -> Getattr h9; Setattr h9 size=0; Setattr h9 size=10 | nul*10",
		"Setattr h9 1 size=0 => 0 -> Setattr h9 size=0 | empty",
		"Release h9 -> Release h9 | empty",
	},
}, {
	name: "a truncate to 0 after the handle wrote", record: "b-ftrunc-pinned-r1, written before its ftruncate",
	steps: []string{
		"Open h9 0o100001 1 -> Open h9 | old",
		"Write h9 1 len=10 -> Write h9 len=10 | a*10 old[10:]",
		"Setattr h9 1 size=0 => 0 -> Setattr h9 size=0 | empty",
		"Release h9 -> Release h9 | empty",
	},
}, {
	name: "a truncate to 0 again after the first write", record: "b-ftrunc-pinned-r1, then a second ftruncate",
	steps: []string{
		"Open h9 0o100001 1 -> Open h9 | old",
		"Setattr h9 1 size=0 => 0 -> Getattr h9 | old",
		"Write h9 1 len=10 -> WriteCut h9 len=10 | a*10",
		"Setattr h9 1 size=0 => 0 -> Setattr h9 size=0 | empty",
		"Release h9 -> Release h9 | empty",
	},
}, {
	name: "open(O_WRONLY|O_TRUNC), then ftruncate to 0", record: "b-trunc-pinned-r1, then b-ftrunc-pinned-r1's ftruncate",
	steps: []string{
		"Open h3 0o100001 1 -> Open h3 | old",
		"Setattr NONE 1 size=0 => 0 -> Getattr NONE | old",
		"Setattr h3 1 size=0 => 0 -> Getattr h3 | old",
		"Write h3 1 len=33 -> WriteCut h3 len=33 | a*33",
		"Release h3 -> Release h3 | a*33",
	},
}, {
	name: "a sync with no write", record: "b-ftrunc-pinned-r1, b-fsync-pinned-r1 without the write",
	steps: []string{
		"Open h9 0o100001 1 -> Open h9 | old",
		"Setattr h9 1 size=0 => 0 -> Getattr h9 | old",
		"Fsync h9 1 -> Getattr h9; Setattr h9 size=0; Fsync h9 | empty",
		"Release h9 -> Release h9 | empty",
	},
}, {
	name: "a close with no write", record: "b-ftrunc-pinned-r1 without the write",
	steps: []string{
		"Open h9 0o100001 1 -> Open h9 | old",
		"Setattr h9 1 size=0 => 0 -> Getattr h9 | old",
		"Read h9 1 => 0 -> | old",
		"Release h9 -> Release h9 | old",
	},
}, {
	name: "a second writer opens while one holds", record: "b-trunc-pinned-r1 twice",
	steps: []string{
		"Open h3 0o100001 1 -> Open h3 | old",
		"Setattr NONE 1 size=0 => 0 -> Getattr NONE | old",
		"Open h4 0o100001 1 -> Open h4; Getattr h3; Setattr h3 size=0 | empty",
		"Write h4 1 off=2 len=3 -> Write h4 off=2 len=3 | nul*2 a*3",
		"Write h3 1 len=2 -> Write h3 len=2 | b*2 a*3",
		"Release h3 -> Release h3 | b*2 a*3",
		"Release h4 -> Release h4 | b*2 a*3",
	},
}, {
	name: "another writer writes while one holds", record: "b-ftrunc-pinned-r1 with another writer",
	steps: []string{
		"Open h3 0o100001 1 -> Open h3 | old",
		"Open h4 0o100001 1 -> Open h4 | old",
		"Setattr h3 1 size=0 => 0 -> Getattr h3 | old",
		"Write h4 1 len=3 -> Getattr h3; Setattr h3 size=0; Write h4 len=3 | a*3",
		"Write h3 1 len=2 -> Write h3 len=2 | b*2 a*1",
		"Release h3 -> Release h3 | b*2 a*1",
		"Release h4 -> Release h4 | b*2 a*1",
	},
}, {
	name: "another writer truncates to 0 while one holds", record: "b-ftrunc-pinned-r1 with another writer",
	steps: []string{
		"Open h3 0o100001 1 -> Open h3 | old",
		"Open h4 0o100001 1 -> Open h4 | old",
		"Setattr h3 1 size=0 => 0 -> Getattr h3 | old",
		"Setattr h4 1 size=0 => 0 -> Getattr h3; Setattr h3 size=0; Setattr h4 size=0 | empty",
		"Write h3 1 len=2 -> Write h3 len=2 | a*2",
		"Release h3 -> Release h3 | a*2",
		"Release h4 -> Release h4 | a*2",
	},
}, {
	name: "a holder closes with no write while another writer is open", record: "b-ftrunc-pinned-r1 with another writer",
	steps: []string{
		"Open h3 0o100001 1 -> Open h3 | old",
		"Open h4 0o100001 1 -> Open h4 | old",
		"Setattr h3 1 size=0 => 0 -> Getattr h3 | old",
		"Release h3 -> Release h3 | old",
		"Getattr NONE 1 => 300 -> Getattr NONE | old",
		"Write h4 1 len=3 -> Write h4 len=3 | a*3 old[3:]",
		"Release h4 -> Release h4 | a*3 old[3:]",
	},
}, {
	name: "a truncate by path with two writers open", record: "b-trunc-pinned-r1 with another writer",
	steps: []string{
		"Open h4 0o100001 1 -> Open h4 | old",
		"Write h4 1 len=3 -> Write h4 len=3 | a*3 old[3:]",
		"Open h3 0o100001 1 -> Open h3 | a*3 old[3:]",
		"Setattr NONE 1 size=0 => 0 -> Setattr NONE size=0 | empty",
		"Write h3 1 len=33 -> Write h3 len=33 | b*33",
		"Release h3 -> Release h3 | b*33",
		"Release h4 -> Release h4 | b*33",
	},
}, {
	name: "truncate(path, 0)", record: "b-pathtrunc-pinned-r1",
	steps: []string{
		"Getattr NONE 1 => 300 -> Getattr NONE | old",
		"Setattr NONE 1 size=0 => 0 -> Setattr NONE size=0 | empty",
	},
}, {
	name: "a restore between the truncate and a shorter write", record: "b-pause-pinned-1 with the save after the Setattr",
	steps: []string{
		"Open h3 0o100001 1 -> Open h3 | old",
		"Setattr NONE 1 size=0 => 0 -> Getattr NONE | old",
		"restore",
		"Write h3 1 len=33 -> WriteCut h3 len=33 | a*33",
		"Release h3 -> Release h3 | a*33",
	},
}, {
	name: "a late Release of the last rewrite", record: "b-loop-pinned, Release after the next Open",
	steps: []string{
		"Open h1 0o100001 1 -> Open h1 | old",
		"Setattr h1 1 size=0 => 0 -> Getattr h1 | old",
		"Write h1 1 len=40 -> WriteCut h1 len=40 | a*40",
		"Open h2 0o100001 1 -> Open h2 | a*40",
		"Setattr h2 1 size=0 => 0 -> Getattr h2 | a*40",
		"Release h1 -> Release h1 | a*40",
		"Write h2 1 len=20 -> WriteCut h2 len=20 | b*20",
		"Release h2 -> Release h2 | b*20",
	},
}, {
	name: "a handle the service registered after a restore", record: "b-pause-pinned-1, Getattr through a closed handle",
	steps: []string{
		"Open h1 0o100001 1 -> Open h1 | old",
		"restore",
		"Getattr h1 1 => 300 -> Getattr h1 | old",
		"Open h2 0o100001 1 -> Open h2 | old",
		"Setattr h2 1 size=0 => 0 -> Getattr h2 | old",
		"Write h2 1 len=20 -> WriteCut h2 len=20 | a*20",
		"Release h2 -> Release h2 | a*20",
		"Release h1 -> Release h1 | a*20",
	},
}, {
	name: "below the reserve, a first write longer than the file", record: "b-ftrunc-pinned-r1, reserve low",
	steps: []string{
		"reserve low",
		"Open h9 0o100001 1 -> Open h9 | old",
		"Setattr h9 1 size=0 => 0 -> Getattr h9 | old",
		"Write h9 1 len=400 -> WriteCut h9 len=400 | a*400",
		"Release h9 -> Release h9 | a*400",
	},
}, {
	name: "below the reserve, a first write past the file's blocks", record: "b-ftrunc-pinned-r1, reserve low",
	steps: []string{
		"reserve low",
		"Open h9 0o100001 1 -> Open h9 | old",
		"Setattr h9 1 size=0 => 0 -> Getattr h9 | old",
		"Write h9 1 len=70000 = ENOSPC -> WriteCut h9 len=70000 | old",
		"Write h9 1 len=40 -> WriteCut h9 len=40 | b*40",
		"Release h9 -> Release h9 | b*40",
	},
}, {
	name: "a truncate by path held, the file replaced on the host, a sync", record: "b-trunc-pinned-r1, b-fsync-pinned-r1 without the write",
	steps: []string{
		"Open h3 0o100001 1 -> Open h3 | old",
		"Setattr NONE 1 size=0 => 0 -> Getattr NONE | old",
		"replace",
		"Fsync h3 1 -> Getattr h3; Setattr h3 size=0; Fsync h3 | new",
		"Release h3 -> Release h3 | new",
	},
}, {
	name: "a truncate by path held, a restore, the file replaced on the host, a sync", record: "b-pause-pinned-1, b-fsync-pinned-r1 without the write",
	steps: []string{
		"Open h3 0o100001 1 -> Open h3 | old",
		"Setattr NONE 1 size=0 => 0 -> Getattr NONE | old",
		"restore",
		"replace",
		"Fsync h3 1 = ESTALE -> Getattr h3; Fsync h3 | new",
		"Release h3 -> Release h3 | new",
	},
}, {
	name: "a service without WriteCut, the file replaced on the host while held", record: "b-trunc-pinned-r1, restored onto an older service",
	steps: []string{
		"restore old",
		"Open h3 0o100001 1 -> Open h3 | old",
		"Setattr NONE 1 size=0 => 0 -> Getattr NONE | old",
		"replace",
		"Write h3 1 len=33 -> Getattr h3; Setattr h3 size=0; Write h3 len=33 | new",
		"Release h3 -> Release h3 | new",
	},
}, {
	name: "a service without WriteCut", record: "b-trunc-pinned-r1, restored onto an older service",
	steps: []string{
		"restore old",
		"Open h3 0o100001 1 -> Open h3 | old",
		"Setattr NONE 1 size=0 => 0 -> Getattr NONE | old",
		"Write h3 1 len=33 -> Getattr h3; Setattr h3 size=0; Write h3 len=33 | a*33",
		"Release h3 -> Release h3 | a*33",
		"Open h4 0o100001 1 -> Open h4 | a*33",
		"Setattr NONE 1 size=0 => 0 -> Setattr NONE size=0 | empty",
		"Write h4 1 len=20 -> Write h4 len=20 | b*20",
		"Release h4 -> Release h4 | b*20",
		"restore",
		"Open h5 0o100001 1 -> Open h5 | b*20",
		"Setattr NONE 1 size=0 => 0 -> Getattr NONE | b*20",
		"Write h5 1 len=10 -> WriteCut h5 len=10 | c*10",
		"Release h5 -> Release h5 | c*10",
	},
}}

var holdErrnos = map[string]syscall.Errno{"": 0, "ENOSPC": unix.ENOSPC, "ESTALE": unix.ESTALE}

// holdReplay replays steps on a new VM over a new home, the file at rel
// named "1" by p, and checks each step; it returns the requests the kernel
// sent and the calls the service received.
func holdReplay(t *testing.T, steps []string, rel, p string, pinned, check bool) (kernel []proto.Message, got []sent) {
	t.Helper()
	home := pinnedHome(t)
	host := filepath.Join(home, rel)
	v := newGuestVM(t, home, pinned)
	before := inode(t, host)
	files := map[string]*file{}
	writes := 0
	for _, step := range steps {
		switch step {
		case "restore", "restore old":
			v.restore(step == "restore old")
			continue
		case "reserve low", "reserve high":
			v.reserve(step == "reserve low")
			continue
		case "replace":
			if err := os.WriteFile(host+".new", []byte(madeUp(rel, "new", 300)), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(host+".new", host); err != nil {
				t.Fatal(err)
			}
			before = inode(t, host)
			continue
		}
		request, rest, _ := strings.Cut(step, "->")
		want, wantHost, _ := strings.Cut(rest, "|")
		request, want = strings.TrimSpace(request), strings.TrimSpace(want)
		request, answered, sized := strings.Cut(request, " => ")
		request, errName, _ := strings.Cut(request, " = ")
		f := strings.Fields(request)
		method, ref, fields := f[0], f[1], f[2:]
		var fh *file
		var flags int
		if ref != "NONE" {
			fh = files[ref]
			if fh == nil && method == "Open" {
				n, err := strconv.ParseUint(fields[0], 0, 32)
				if err != nil {
					t.Fatal(err)
				}
				flags, fields = int(n), fields[1:]
			}
		}
		path := p
		if len(fields) > 0 && fields[0] == "1" {
			fields = fields[1:]
		}
		set := map[string]int64{}
		for _, kv := range fields {
			k, val, _ := strings.Cut(kv, "=")
			n, err := strconv.ParseInt(val, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			set[k] = n
		}
		var errno syscall.Errno
		var answer uint64
		switch method {
		case "Open":
			id, _ := strconv.ParseUint(strings.TrimPrefix(ref, "h"), 10, 64)
			files[ref], errno = v.open(id, flags, path)
			kernel = append(kernel, &guestpb.HomeOpenRequest{Path: path, Handle: handle(id, flags)})
		case "Getattr":
			if fh == nil && ref != "NONE" {
				id, _ := strconv.ParseUint(strings.TrimPrefix(ref, "h"), 10, 64)
				fh = &file{handle: handle(id, unix.O_WRONLY), fsys: v.fsys, share: uint32(shareOf(path))}
			}
			answer, errno = v.getattr(path, fh)
			kernel = append(kernel, &guestpb.HomeNodeRequest{Path: path, Handle: handleOfFile(fh)})
		case "Setattr":
			req := &guestpb.HomeSetattrRequest{}
			if n, ok := set["size"]; ok {
				req.Size = proto.Uint64(uint64(n))
			}
			if n, ok := set["mode"]; ok {
				req.Mode = proto.Uint32(uint32(n))
			}
			answer, errno = v.setattr(path, fh, req)
			kernel = append(kernel, req)
		case "Write":
			data := strings.Repeat(string(rune('a'+writes)), int(set["len"]))
			writes++
			errno = v.write(fh, path, set["off"], data)
			kernel = append(kernel, &guestpb.HomeWriteRequest{Path: path, Handle: fh.handle, Offset: set["off"], Data: []byte(data)})
		case "Fsync":
			errno = v.fsync(fh, path)
			kernel = append(kernel, &guestpb.HomeHandleRequest{Path: path, Handle: fh.handle})
		case "Read":
			var data string
			data, errno = v.read(fh, path)
			answer = uint64(len(data))
			kernel = append(kernel, &guestpb.HomeReadRequest{Path: path, Handle: fh.handle, Size: maxIO})
		case "Release":
			errno = v.release(fh)
			kernel = append(kernel, &guestpb.HomeHandleRequest{Handle: fh.handle})
		default:
			t.Fatalf("%q: no such request", step)
		}
		calls := v.calls()
		got = append(got, calls...)
		if !check {
			continue
		}
		if errno != holdErrnos[errName] {
			t.Errorf("%s = %v, want %v", request, errno, holdErrnos[errName])
		}
		if sized && strconv.FormatUint(answer, 10) != answered {
			t.Errorf("%s answered size %d, want %s", request, answer, answered)
		}
		if s := summary(calls); s != want {
			t.Errorf("%s: the service received %q, want %q", request, s, want)
		}
		if h, w := readHost(t, host), hostContent(t, wantHost, rel); h != w {
			t.Errorf("after %s the host file is %d bytes %.40q, want %d bytes %.40q", request, len(h), h, len(w), w)
		}
		if after := inode(t, host); after != before {
			t.Errorf("after %s the host file went from inode %d to %d", request, before, after)
		}
	}
	return kernel, got
}

func summary(calls []sent) string {
	var out []string
	for _, c := range calls {
		var h *guestpb.HomeHandle
		var parts []string
		switch r := c.req.(type) {
		case *guestpb.HomeOpenRequest:
			h = r.GetHandle()
		case *guestpb.HomeNodeRequest:
			h = r.GetHandle()
		case *guestpb.HomeHandleRequest:
			h = r.GetHandle()
		case *guestpb.HomeReadRequest:
			h = r.GetHandle()
		case *guestpb.HomeSetattrRequest:
			h = r.GetHandle()
			if r.Size != nil {
				parts = append(parts, fmt.Sprintf("size=%d", r.GetSize()))
			}
			if r.Mode != nil {
				parts = append(parts, fmt.Sprintf("mode=%d", r.GetMode()))
			}
		case *guestpb.HomeWriteRequest:
			h = r.GetHandle()
			if r.GetOffset() != 0 {
				parts = append(parts, fmt.Sprintf("off=%d", r.GetOffset()))
			}
			parts = append(parts, fmt.Sprintf("len=%d", len(r.GetData())))
		}
		ref := "NONE"
		if h != nil {
			ref = fmt.Sprintf("h%d", h.GetId())
		}
		out = append(out, strings.Join(append([]string{c.method, ref}, parts...), " "))
	}
	return strings.Join(out, "; ")
}

func hostContent(t *testing.T, spec, rel string) string {
	t.Helper()
	old := madeUp(rel, "old", 300)
	var b strings.Builder
	for _, part := range strings.Fields(spec) {
		switch {
		case part == "old":
			b.WriteString(old)
		case part == "new":
			b.WriteString(madeUp(rel, "new", 300))
		case part == "empty":
		case strings.HasPrefix(part, "old["):
			k, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(part, "old["), ":]"))
			if err != nil {
				t.Fatal(err)
			}
			b.WriteString(old[k:])
		default:
			what, count, _ := strings.Cut(part, "*")
			n, err := strconv.Atoi(count)
			if err != nil {
				t.Fatal(err)
			}
			if what == "nul" {
				what = "\x00"
			}
			b.WriteString(strings.Repeat(what, n))
		}
	}
	return b.String()
}

func TestAPinnedFileAnswersTheRecordedGuestSequences(t *testing.T) {
	for _, c := range holdCases {
		t.Run(c.name, func(t *testing.T) {
			for _, rel := range pinnedNames {
				t.Run(rel, func(t *testing.T) { holdReplay(t, c.steps, rel, pinnedShare(rel), true, true) })
			}
		})
	}
}

// With no share marked pinned, and through a share not marked, the helper
// sends the service exactly the kernel's requests, as before.
func TestWithoutThePinnedMarkTheHelperSendsTheKernelsRequests(t *testing.T) {
	rel := pinnedNames[0]
	for _, c := range holdCases {
		for name, run := range map[string]struct {
			p      string
			pinned bool
		}{"no share marked": {pinnedShare(rel), false}, "a plain subpath share": {plainShare, true}, "the home share": {"0/" + rel, true}} {
			t.Run(c.name+" through "+name, func(t *testing.T) {
				kernel, got := holdReplay(t, c.steps, rel, run.p, run.pinned, false)
				if len(got) != len(kernel) {
					t.Fatalf("the service received %d calls for the kernel's %d requests: %s", len(got), len(kernel), summary(got))
				}
				for i := range got {
					if !proto.Equal(got[i].req, kernel[i]) {
						t.Errorf("call %d: the service received %s %v, the kernel sent %v", i, got[i].method, got[i].req, kernel[i])
					}
				}
			})
		}
	}
}
