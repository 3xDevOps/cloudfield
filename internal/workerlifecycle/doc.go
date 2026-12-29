// Package workerlifecycle orders, on a controller, the life of a session
// whose sandbox is on a worker: its create and first boot
// (workerplacement), its pause, resume and stop, the recovery points those
// owe (workerpoint), its release (workercapture, workerrelease) and its
// replacement after its worker is lost (workerreplace, workerrecovery).
//
// The controller configures a Lifecycle when it enables worker sessions.
// New returns ErrOff unless Config.On is set. The controller supplies the
// placer, access to workers over admitted links and the session records.
// The Lifecycle opens no connection and signs nothing.
//
// A session is on this server or on workers, never both. A session given
// to a Lifecycle is never started on this server by it: a create that is
// refused, fails or is not answered leaves the session where its record
// says it is. A worker's silence, a timeout and a lost answer change no
// record. A session leaves a worker only on that worker's confirmation of
// a release, on its own answer that it holds nothing of the session, or by
// a replacement, which asks for the proof that the worker is lost before
// and after it restores anything.
package workerlifecycle
