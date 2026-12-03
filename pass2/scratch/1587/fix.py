import sys
p='/tmp/wt/1587/internal/edge/agent/relay.go'
s=open(p).read()
old='''func (a *Agent) carried(s *session, m edgeproto.Carried) error {
	a.mu.Lock()
	if a.grace'''
new='''func (a *Agent) carried(s *session, m edgeproto.Carried) error {
	a.mu.Lock()
	gone := a.carriedLocked(m)
	a.mu.Unlock()
	for _, id := range gone {
		if err := s.send(edgeproto.ConnClosed{ConnID: id}); err != nil {
			return err
		}
	}
	return nil
}

// carriedLocked is carried with a.mu held; it returns the listed
// connections the server does not hold.
func (a *Agent) carriedLocked(m edgeproto.Carried) []string {
	if a.grace'''
assert old in s; s=s.replace(old,new)
old2='''			cancel()
		}
	}
	a.mu.Unlock()
	for _, id := range gone {
		if err := s.send(edgeproto.ConnClosed{ConnID: id}); err != nil {
			return err
		}
	}
	return nil
}
'''
new2='''			cancel()
		}
	}
	return gone
}
'''
assert old2 in s; s=s.replace(old2,new2)
open(p,'w').write(s)
p='/tmp/wt/1587/internal/edge/agent/relayed_test.go'
s=open(p).read()
old='''	time.Sleep(3 * a.carriedGrace)
	a.mu.Unlock()
	if err := a.carried(nil, edgeproto.Carried{Conns: []edgeproto.CarriedConn{{ConnID: connID}}}); err != nil {
		t.Fatal(err)
	}
'''
new='''	time.Sleep(3 * a.carriedGrace)
	a.carriedLocked(edgeproto.Carried{Conns: []edgeproto.CarriedConn{{ConnID: connID}}})
	a.mu.Unlock()
'''
assert old in s; s=s.replace(old,new)
open(p,'w').write(s)
