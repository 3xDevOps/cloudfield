// Package workerrecovery restores one primary checkout and state disk on a
// replacement worker. The caller authenticates the endpoints, holds session
// exclusion through each transfer, and keeps the original placement in the
// database until the replacement is ready. It must fence the old machine
// before recovery and recheck the reserved generation before handover.
//
// Restore supplies either both disks or only state. In the latter case the
// caller prepares the recorded checkout on a fresh disk and calls RestoreGit
// with the agent held. These operations never authorize deletion or start
// the agent.
package workerrecovery
