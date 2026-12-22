// Package workercapture stores, on a controller, the stopped sandbox a
// worker holds for one session, and returns the request that asks the
// worker to remove it.
//
// It covers one case only: a session whose sandbox was created under a
// serve order, booted, is stopped, and has a state disk and its own
// checkout and no other. Everything else is refused, as
// internal/workerrelease refuses it on the worker.
//
// The package reads and writes the controller's own database and artifact
// folder and nothing else. It opens no connection, signs nothing and asks
// nothing of a worker or a guest. Its caller:
//
//   - authenticates the worker and the link both images and the inventory
//     arrive on, and takes the create statement, the order reference and
//     the admission from what the controller kept when the worker first
//     admitted the create, never from what the worker sends now;
//   - holds the session, against every start, move and other capture of
//     it, from before the inventory is read until the worker has answered
//     the returned request;
//   - has the worker keep the sandbox stopped, with no create, boot or
//     resume of it, from before the inventory is read until both images
//     are read to their end and Capture has returned. The worker keeps it
//     no longer: when the request arrives it reads the sandbox again
//     under its own lock, and refuses one that woke or changed since;
//   - waits for whatever copy of the database and the folder its
//     deployment requires beyond this machine before it sends the request:
//     a nil error says only that this machine's disk holds them;
//   - sends the request on the authenticated link, where the worker checks
//     it with workerrelease.Verify against its own journal and inventory.
package workercapture
