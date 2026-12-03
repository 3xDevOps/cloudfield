package hostcall

// Last is the position of the last call taken on run, which survives a
// restart and the compaction; zeros for a run it never saw.
func (r *Runner) Last(run string) (generation, seq int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.last[run]
	return p.generation, p.seq
}
