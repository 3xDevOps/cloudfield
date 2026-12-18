package hostcall

// Last is the position of the last call taken on run, which survives a
// restart and the compaction; zeros for a run it never saw.
func (r *Runner) Last(run string) (generation, seq int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.last[lane{run: run}]
	return p.generation, p.seq
}

// LastOf is the sequence of the last call taken on generation of run by
// a runner that keeps generations apart; 0 for one it never saw.
func (r *Runner) LastOf(run string, generation int64) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last[lane{run, generation}].seq
}
