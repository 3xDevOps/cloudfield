package helper

import "os"

// spikeTrampolineEnv is the spike's switch for B6: with /run/spike-asyncpreemptoff
// in the guest, the helper binary that execs a program runs without the Go
// runtime's asynchronous preemption signal, which otherwise interrupts an
// execve waiting on the file service.
func spikeTrampolineEnv() []string {
	if _, err := os.Stat("/run/spike-asyncpreemptoff"); err == nil {
		return []string{"GODEBUG=asyncpreemptoff=1"}
	}
	return nil
}
