// Package workerpoint takes, on a controller, the recovery points of a
// session whose sandbox is on a worker: it asks the worker for a copy of
// the session's state disk and stores it through workerrecovery, where the
// newest two good points are kept.
//
// The controller starts a Trigger for scheduled recovery points only
// when running sessions on joined machines. The caller
// authenticates the worker, binds the link to the session's team and
// controller, and holds whatever excludes every start, move, release and
// other capture of the session while a point is taken. A caller that
// takes a point, stops the sandbox, finishes its work on the checkout and
// releases the sandbox holds the session once, for all of it, and gives
// Points a Hold that answers only while that hold is kept: the wake the
// point returned is then the wake the release names. No path, key or
// secret of the controller reaches the worker: the worker sends bytes and
// its own readings of them, and every one is checked here before a point
// is kept. A point gives no leave to remove anything on a worker.
package workerpoint
