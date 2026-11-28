//go:build kvm

package vm

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	memcheckSock  = "/run/memcheck.sock"
	memcheckPage  = 4096
	memcheckChunk = 1 << 20
	// memcheckChurn is what the two live loops take and free each round:
	// one holds its memory for up to 300 ms, the other frees it at once.
	memcheckChurn, memcheckFastChurn = 64 << 20, 16 << 20
	memcheckGamma                    = 0x9e3779b97f4a7c15
)

// TestKVMMemcheckNow runs inside a guest, from the test binary. With a
// number in AETHER_VM_TEST_MEMCHECK it holds that many MiB of pattern and
// answers on memcheckSock; with anything else it sends that line there and
// prints the answer.
func TestKVMMemcheckNow(t *testing.T) {
	mode := os.Getenv("AETHER_VM_TEST_MEMCHECK")
	if mode == "" {
		t.Skip("runs inside a guest only")
	}
	if mib, err := strconv.Atoi(mode); err == nil {
		t.Fatal(memcheckServe(mib))
	}
	conn, err := net.Dial("unix", memcheckSock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err = fmt.Fprintln(conn, mode); err != nil {
		t.Fatal(err)
	}
	if _, err = io.Copy(os.Stdout, conn); err != nil {
		t.Fatal(err)
	}
}

func memcheckMix(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	return x ^ x>>31
}

// memcheckFill writes generation gen into mem, whose first page has index
// first: each page holds the generation, its index, then words no other
// page or generation has.
func memcheckFill(mem []byte, first, gen uint64) {
	for p := 0; p < len(mem); p += memcheckPage {
		index := first + uint64(p/memcheckPage)
		seed := memcheckMix(index*memcheckGamma + gen)
		binary.LittleEndian.PutUint64(mem[p:], gen)
		binary.LittleEndian.PutUint64(mem[p+8:], index)
		for i := 2; i < memcheckPage/8; i++ {
			binary.LittleEndian.PutUint64(mem[p+i*8:], seed+uint64(i)*memcheckGamma)
		}
	}
}

// memcheckRead returns the generation mem's first page names and how many
// of its pages are not whole pages of that generation with their own index.
func memcheckRead(mem []byte, first uint64) (gen uint64, bad int) {
	gen = binary.LittleEndian.Uint64(mem)
	for p := 0; p < len(mem); p += memcheckPage {
		index := first + uint64(p/memcheckPage)
		seed := memcheckMix(index*memcheckGamma + gen)
		whole := binary.LittleEndian.Uint64(mem[p:]) == gen && binary.LittleEndian.Uint64(mem[p+8:]) == index
		for i := 2; whole && i < memcheckPage/8; i++ {
			whole = binary.LittleEndian.Uint64(mem[p+i*8:]) == seed+uint64(i)*memcheckGamma
		}
		if !whole {
			bad++
		}
	}
	return gen, bad
}

func memcheckMap(size int) ([]byte, error) {
	return unix.Mmap(-1, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_ANON|unix.MAP_PRIVATE)
}

// memcheckHigh counts the pages of mem whose guest physical address is past
// 4 GiB.
func memcheckHigh(mem []byte) (int, error) {
	pagemap, err := os.Open("/proc/self/pagemap")
	if err != nil {
		return 0, err
	}
	defer func() { _ = pagemap.Close() }()
	entries := make([]byte, len(mem)/memcheckPage*8)
	if _, err = pagemap.ReadAt(entries, int64(uintptr(unsafe.Pointer(unsafe.SliceData(mem)))/memcheckPage*8)); err != nil {
		return 0, err
	}
	high := 0
	for i := 0; i < len(entries); i += 8 {
		// Bits 0 to 54 of an entry are the page's frame number.
		if binary.LittleEndian.Uint64(entries[i:])&(1<<55-1) >= 4<<30/memcheckPage {
			high++
		}
	}
	return high, nil
}

// memcheckServe holds mib MiB of locked memory, every page stamped with
// its index and generation 1, beside two loops that take memory, check
// that it reads as zero, stamp it, read it back and free it, so page frames
// change hands through every list of free frames, punch, save and wake.
// Each connection sends one line:
//
//	rewrite <gen> <rem>  stamp every chunk whose index is rem modulo 3
//	verify               read every page; report each chunk's generation
//	                     in runs of gen*chunks, the pages that are bad and
//	                     the pages past 4 GiB of guest memory
//
// Every answer starts with the process, the boot, the loops' rounds, the
// pages they read back changed and the new pages that were not zero.
func memcheckServe(mib int) error {
	mem, err := memcheckMap(mib * memcheckChunk)
	if err != nil {
		return err
	}
	// Locked, or the guest would swap the pattern out and a wake would
	// read it from the swap disk.
	if err = unix.Mlock(mem); err != nil {
		return err
	}
	memcheckFill(mem, 0, 1)
	var rounds, torn, nonzero atomic.Uint64
	churn := func(size int, first uint64, hold time.Duration) {
		zero := make([]byte, memcheckPage)
		for round := uint64(1); ; round++ {
			live, mapErr := memcheckMap(size)
			if mapErr != nil {
				torn.Add(1)
				time.Sleep(time.Second)
				continue
			}
			for p := 0; p < size; p += memcheckPage {
				if !bytes.Equal(live[p:p+memcheckPage], zero) {
					nonzero.Add(1)
				}
			}
			memcheckFill(live, first, round)
			time.Sleep(time.Duration(round%4) * hold)
			if gen, bad := memcheckRead(live, first); gen != round || bad != 0 {
				torn.Add(uint64(max(bad, 1)))
			}
			_ = unix.Munmap(live)
			rounds.Add(1)
		}
	}
	go churn(memcheckChurn, 1<<40, 100*time.Millisecond)
	go churn(memcheckFastChurn, 2<<40, 0)
	_ = os.Remove(memcheckSock)
	l, err := net.Listen("unix", memcheckSock)
	if err != nil {
		return err
	}
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		line, _ := bufio.NewReader(conn).ReadString('\n')
		// Read for every answer: a copy from before a save would vouch for
		// a kernel that is not the one answering.
		boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
		if err != nil {
			return err
		}
		stat, err := os.ReadFile("/proc/self/stat")
		if err != nil {
			return err
		}
		// Field 22, the start time, counted from after the command's ")".
		started := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))[19]
		answer := fmt.Sprintf("MEMCHECK id=%d/%s/%s rounds=%d torn=%d nonzero=%d", os.Getpid(), started, strings.TrimSpace(string(boot)), rounds.Load(), torn.Load(), nonzero.Load())
		switch args := strings.Fields(line); {
		case len(args) == 3 && args[0] == "rewrite":
			gen, _ := strconv.ParseUint(args[1], 10, 64)
			rem, _ := strconv.Atoi(args[2])
			for c := rem; c < mib; c += 3 {
				memcheckFill(mem[c*memcheckChunk:(c+1)*memcheckChunk], uint64(c)*memcheckChunk/memcheckPage, gen)
			}
		case len(args) == 1 && args[0] == "verify":
			var runs strings.Builder
			var bad, n int
			var run uint64
			for c := range mib {
				gen, chunkBad := memcheckRead(mem[c*memcheckChunk:(c+1)*memcheckChunk], uint64(c)*memcheckChunk/memcheckPage)
				bad += chunkBad
				if n > 0 && gen != run {
					fmt.Fprintf(&runs, "%d*%d,", run, n)
					n = 0
				}
				run, n = gen, n+1
			}
			high, err := memcheckHigh(mem)
			if err != nil {
				return err
			}
			answer += fmt.Sprintf(" bad=%d high=%d gens=%s%d*%d", bad, high, runs.String(), run, n)
		}
		_, _ = fmt.Fprintln(conn, answer)
		_ = conn.Close()
	}
}
