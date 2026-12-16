package scheduler

import (
	"github.com/3xDevOps/cloudfield/internal/acphost"
	"github.com/3xDevOps/cloudfield/internal/domain"
)

// Withhold has run's session give its agent no message a person sent it,
// and takes every such message it holds out of the hold: queued behind the
// agent's turn, kept while the session was saved, or kept for its sandbox
// or conversation. It returns their room message ids, and settle, which
// tells each sender that no agent took the message; call it once the room
// has recorded what became of them. A message on its way to the agent
// meanwhile is let go with acphost.ErrWithheld where it is handed over.
func (s *Scheduler) Withhold(run domain.RunID) (messages []string, settle func()) {
	s.withheldMu.Lock()
	s.withheld[run] = true
	s.withheldMu.Unlock()
	var queued []acphost.Queued
	if sess := s.acp.session(run); sess != nil {
		queued = sess.Withhold()
	}
	queued = append(queued, s.acp.withholdBehind(run)...)
	parked := s.withholdParked(run)
	for _, q := range queued {
		messages = append(messages, q.Tag())
	}
	for _, p := range parked {
		messages = append(messages, p.prompt.MessageID)
	}
	return messages, func() {
		for _, q := range queued {
			q.Withheld()
		}
		for _, p := range parked {
			if p.delivered != nil {
				p.delivered(acphost.ErrWithheld)
			}
		}
	}
}

// Unwithhold lets people's messages reach run's agent again.
func (s *Scheduler) Unwithhold(run domain.RunID) {
	s.withheldMu.Lock()
	defer s.withheldMu.Unlock()
	delete(s.withheld, run)
}

// withholds reports whether run's agent takes no message a person sent.
func (s *Scheduler) withholds(run domain.RunID) bool {
	s.withheldMu.Lock()
	defer s.withheldMu.Unlock()
	return s.withheld[run]
}

// withholdParked takes the messages people sent run out of the prompts
// parked for it.
func (s *Scheduler) withholdParked(run domain.RunID) []parkedPrompt {
	s.parkedMu.Lock()
	defer s.parkedMu.Unlock()
	q := s.parked[run]
	if q == nil {
		return nil
	}
	var taken, kept []parkedPrompt
	for _, p := range q.prompts {
		if p.prompt.MessageID != "" {
			taken = append(taken, p)
		} else {
			kept = append(kept, p)
		}
	}
	q.prompts = kept
	// An empty hold left behind would keep every later prompt.
	if len(kept) == 0 && !q.draining {
		delete(s.parked, run)
	}
	return taken
}

// withholdBehind takes the messages people sent run out of the prompts a
// save took off its queue.
func (d *acpDriver) withholdBehind(run domain.RunID) []acphost.Queued {
	d.mu.Lock()
	defer d.mu.Unlock()
	var taken, kept []acphost.Queued
	for _, q := range d.behind[run] {
		if q.Tag() != "" {
			taken = append(taken, q)
		} else {
			kept = append(kept, q)
		}
	}
	if len(kept) == 0 {
		delete(d.behind, run)
	} else {
		d.behind[run] = kept
	}
	return taken
}
