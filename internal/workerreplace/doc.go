// Package workerreplace restores a session whose worker is lost on another
// worker and hands the session over to it: it orders the controller's
// recovery calls (workerrecovery), the replacement worker's staging and
// held guest, and the one store write that moves the session.
//
// After confirming worker loss, workerlifecycle.Lifecycle.Replace calls
// Replacement.Replace while holding the session. The caller authenticates
// both machines and supplies proof that the lost machine is fenced and
// that the replacement's generation is the reconciled one.
package workerreplace
