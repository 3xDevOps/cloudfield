// Package workerreplace restores a session whose worker is lost on another
// worker and hands the session over to it: it orders the controller's
// recovery calls (workerrecovery), the replacement worker's staging and
// held guest, and the one store write that moves the session.
//
// Nothing calls it yet. Its caller authenticates both machines, holds the
// session's exclusion, and supplies the proof that the lost machine is
// fenced and that the replacement's generation is the reconciled one.
package workerreplace
