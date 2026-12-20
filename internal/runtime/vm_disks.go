package runtime

import "context"

// DiskUseRuntime runs containers whose disks are sparse files on the host,
// which grow as their guests write until the host's filesystem is full.
// DiskUse reports the bytes each container takes on the host, by part.
// HoldDisks stops a paused container's guest entirely, so nothing in it,
// root included, writes more; its next Resume starts it again.
type DiskUseRuntime interface {
	DiskUse(ctx context.Context) (map[ID]DiskParts, error)
	HoldDisks(ctx context.Context, id ID) error
}

// DiskParts is what one container takes of the host's disk, in bytes.
// Memory is its saved memory. Base is the prepared base of its checkout
// disks that no other container or kept disk links, which goes with it.
// Uncounted is set when its files were too many or nested too deep to
// count (disk.SessionEntries, disk.SessionDepth), so the sizes are partial.
type DiskParts struct {
	Root, Data, Cache, State, Checkouts, Memory, Base int64
	Uncounted                                         bool
}

func (p DiskParts) Total() int64 {
	return p.Own() + p.Memory + p.Base
}

// Own is what the container's own writes take. It leaves out Memory, which
// is kept while it sleeps and while it runs again from it, and is bounded
// by its memory, and Base, which
// grows when another container or a kept disk lets go of it.
func (p DiskParts) Own() int64 {
	return p.Root + p.Data + p.Cache + p.State + p.Checkouts
}
