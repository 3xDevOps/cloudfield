package runtime

import "context"

// Failure separates a public explanation from guest output. Only readers
// of the session's transcript may see the evidence or serial console.
type Failure struct {
	Reason   string
	Evidence string
	Console  []byte
	// CodeOnly cannot distinguish the agent's own exit from sandbox loss
	// when the agent is the sandbox's main process.
	CodeOnly bool
}

// ConsoleTailBytes bounds the console retained from one stopped VM.
const ConsoleTailBytes = 64 << 10

// FailureReporter reads the sandbox that just exited, before a boot to
// save the checkout replaces the evidence.
type FailureReporter interface {
	SandboxFailure(ctx context.Context, id ID, code int) (Failure, error)
}
