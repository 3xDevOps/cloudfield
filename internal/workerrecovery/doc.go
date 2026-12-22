// Package workerrecovery restores one primary checkout and state disk on a
// replacement worker. The caller authenticates the endpoints, holds session
// exclusion through each transfer, and keeps the original placement in the
// database until the replacement is ready. It must fence the old machine
// before recovery and recheck the reserved generation before handover.
//
// Restore supplies either both disks or only state. In the latter case the
// caller fills a fresh disk with the base, calls PrepareGit before guest
// Setup and RestoreGit after it, all with the agent held. These operations
// never authorize deletion or start the agent.
//
// RestoreReleased returns a session whose worker confirmed its release,
// from exactly what that release stored, on any worker. It takes no
// machine to be lost.
package workerrecovery
