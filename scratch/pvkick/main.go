// pvkick shows on the running host kernel whether a page-ready completion
// that lands between a paravirtual spinlock kick and the waiter's HLT drops
// the kick (CLO-204). One vCPU, real mode, interrupts off throughout:
//
//	cli; mov eax,5; xor ebx,ebx; xor ecx,ecx; vmcall   KVM_HC_KICK_CPU to itself
//	out 0x11,al                                       exit: the test may queue a page-ready completion
//	hlt                                               only the kick or an NMI may end it
//	out 0x10,al                                       exit: the HLT returned
//
// The completion comes from enabling async page faults (MSR_KVM_ASYNC_PF_EN),
// which queues a wake-all completion; KVM runs it through
// kvm_arch_async_page_present() on the next entry, as it does every page-ready.
package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	kvmCreateVM          = 0xAE01
	kvmGetVcpuMmapSize   = 0xAE04
	kvmCreateVcpu        = 0xAE41
	kvmSetUserMemRegion  = 0x4020AE46
	kvmSetTSSAddr        = 0xAE47
	kvmCreateIRQChip     = 0xAE60
	kvmRun               = 0xAE80
	kvmSetRegs           = 0x4090AE82
	kvmGetSregs          = 0x8138AE83
	kvmSetSregs          = 0x4138AE84
	kvmSetMSRs           = 0x4008AE89
	kvmGetLAPIC          = 0x8400AE8E
	kvmSetLAPIC          = 0x4400AE8F
	kvmGetMPState        = 0x8004AE98
	kvmNMI               = 0xAE9A
	exitIO               = 2
	msrAsyncPFEn         = 0x4b564d02
	msrAsyncPFInt        = 0x4b564d06
	asyncPFEnabled       = 1
	asyncPFDeliveryAsInt = 1 << 3
)

var mpStates = map[uint32]string{0: "RUNNABLE", 1: "UNINITIALIZED", 2: "INIT_RECEIVED", 3: "HALTED", 4: "SIPI_RECEIVED"}

func ioctl(fd int, req, arg uintptr) (uintptr, error) {
	r, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, arg)
	if e != 0 {
		return r, e
	}
	return r, nil
}

func must(r uintptr, err error) uintptr {
	if err != nil {
		panic(err)
	}
	return r
}

type vm struct {
	vcpu int
	run  []byte
	tid  atomic.Int32
	stop atomic.Bool
}

func newVM() *vm {
	kvm, err := syscall.Open("/dev/kvm", syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		panic(err)
	}
	vmfd := int(must(ioctl(kvm, kvmCreateVM, 0)))
	_, _ = ioctl(vmfd, kvmSetTSSAddr, 0xfffbd000)
	must(ioctl(vmfd, kvmCreateIRQChip, 0))
	mem, err := syscall.Mmap(-1, 0, 0x10000, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED|syscall.MAP_ANONYMOUS)
	if err != nil {
		panic(err)
	}
	hypercall := []byte{0x0f, 0x01, 0xc1}
	if info, _ := os.ReadFile("/proc/cpuinfo"); strings.Contains(string(info), "AuthenticAMD") {
		hypercall = []byte{0x0f, 0x01, 0xd9}
	}
	code := append([]byte{0xfa, 0x66, 0xb8, 5, 0, 0, 0, 0x66, 0x31, 0xdb, 0x66, 0x31, 0xc9}, hypercall...)
	code = append(code, 0xe6, 0x11, 0xf4, 0xe6, 0x10, 0xeb, 0xfe)
	copy(mem[0x1000:], code)
	mem[0x1100] = 0xcf                                   // iret: the NMI handler
	binary.LittleEndian.PutUint32(mem[8:], 0x0000_1100) // IVT entry 2 (NMI): 0000:1100
	region := struct {
		slot, flags                 uint32
		gpa, size, userspaceAddress uint64
	}{0, 0, 0, 0x10000, uint64(uintptr(unsafe.Pointer(&mem[0])))}
	must(ioctl(vmfd, kvmSetUserMemRegion, uintptr(unsafe.Pointer(&region))))
	v := &vm{vcpu: int(must(ioctl(vmfd, kvmCreateVcpu, 0)))}
	size := int(must(ioctl(kvm, kvmGetVcpuMmapSize, 0)))
	if v.run, err = syscall.Mmap(v.vcpu, 0, size, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED); err != nil {
		panic(err)
	}
	var sregs [312]byte
	must(ioctl(v.vcpu, kvmGetSregs, uintptr(unsafe.Pointer(&sregs))))
	binary.LittleEndian.PutUint64(sregs[0:], 0)  // cs.base
	binary.LittleEndian.PutUint16(sregs[12:], 0) // cs.selector
	must(ioctl(v.vcpu, kvmSetSregs, uintptr(unsafe.Pointer(&sregs))))
	var regs [18]uint64
	regs[6], regs[16], regs[17] = 0xf000, 0x1000, 0x2 // rsp, rip, rflags (IF off)
	must(ioctl(v.vcpu, kvmSetRegs, uintptr(unsafe.Pointer(&regs))))
	// Software-enable the local APIC (SVR bit 8), as a guest kernel does;
	// KVM dequeues no page-ready for a vCPU whose APIC is off.
	var lapic [1024]byte
	must(ioctl(v.vcpu, kvmGetLAPIC, uintptr(unsafe.Pointer(&lapic))))
	lapic[0xF1] |= 1
	must(ioctl(v.vcpu, kvmSetLAPIC, uintptr(unsafe.Pointer(&lapic))))
	return v
}

func (v *vm) setMSRs(msrs ...[2]uint64) {
	buf := make([]byte, 8+16*len(msrs))
	binary.LittleEndian.PutUint32(buf, uint32(len(msrs)))
	for i, m := range msrs {
		binary.LittleEndian.PutUint32(buf[8+16*i:], uint32(m[0]))
		binary.LittleEndian.PutUint64(buf[8+16*i+8:], m[1])
	}
	if n := must(ioctl(v.vcpu, kvmSetMSRs, uintptr(unsafe.Pointer(&buf[0])))); int(n) != len(msrs) {
		panic(fmt.Sprintf("KVM_SET_MSRS set %d of %d", n, len(msrs)))
	}
}

// runUntil runs the vCPU until it writes port 0x10 (true) or stop is set
// (false). At port 0x11 it calls atKick.
func (v *vm) runUntil(atKick func()) <-chan bool {
	done := make(chan bool, 1)
	go func() {
		runtime.LockOSThread()
		v.tid.Store(int32(syscall.Gettid()))
		for {
			_, err := ioctl(v.vcpu, kvmRun, 0)
			if err == syscall.EINTR || err == syscall.EAGAIN {
				if v.stop.Load() {
					done <- false
					return
				}
				continue
			}
			if err != nil {
				panic(err)
			}
			reason := binary.LittleEndian.Uint32(v.run[8:])
			port := binary.LittleEndian.Uint16(v.run[34:])
			switch {
			case reason == exitIO && port == 0x11:
				if atKick != nil {
					atKick()
				}
			case reason == exitIO && port == 0x10:
				done <- true
				return
			default:
				panic(fmt.Sprintf("unexpected exit %d port %#x", reason, port))
			}
		}
	}()
	return done
}

// wait gives the vCPU 3 seconds to pass the HLT, then pulls it out of KVM_RUN.
func (v *vm) wait(done <-chan bool) bool {
	select {
	case ok := <-done:
		return ok
	case <-time.After(3 * time.Second):
	}
	v.stop.Store(true)
	for {
		_ = syscall.Tgkill(os.Getpid(), int(v.tid.Load()), syscall.SIGURG)
		select {
		case ok := <-done:
			v.stop.Store(false)
			return ok
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (v *vm) mpState() string {
	var s uint32
	must(ioctl(v.vcpu, kvmGetMPState, uintptr(unsafe.Pointer(&s))))
	return mpStates[s]
}

func trial(name string, completion bool) bool {
	v := newVM()
	atKick := func() {}
	if completion {
		atKick = func() {
			v.setMSRs([2]uint64{msrAsyncPFInt, 0xec}, [2]uint64{msrAsyncPFEn, 0x2000 | asyncPFEnabled | asyncPFDeliveryAsInt})
		}
	}
	if v.wait(v.runUntil(atKick)) {
		fmt.Printf("%s: the HLT returned at once: the kick woke the vCPU\n", name)
		return true
	}
	fmt.Printf("%s: STUCK: 3 s after the kick the vCPU is still in its HLT with interrupts off (mp_state %s)\n", name, v.mpState())
	must(ioctl(v.vcpu, kvmNMI, 0))
	if v.wait(v.runUntil(nil)) {
		fmt.Printf("%s: one NMI woke it and the guest went on past the HLT\n", name)
	} else {
		fmt.Printf("%s: still stuck after an NMI (mp_state %s)\n", name, v.mpState())
	}
	return false
}

func main() {
	var u syscall.Utsname
	_ = syscall.Uname(&u)
	release := make([]byte, 0, len(u.Release))
	for _, c := range u.Release {
		if c == 0 {
			break
		}
		release = append(release, byte(c))
	}
	fmt.Printf("host kernel %s\n", release)
	control := trial("kick alone", false)
	bug := trial("kick, then a page-ready completion before the HLT", true)
	if !control {
		fmt.Println("RESULT: inconclusive: the kick alone did not wake the vCPU")
		os.Exit(2)
	}
	if bug {
		fmt.Println("RESULT: this host keeps the kick")
		return
	}
	fmt.Println("RESULT: this host drops the kick: a page-ready completion between a PV spinlock kick and the HLT leaves the vCPU halted until an NMI")
	os.Exit(1)
}
