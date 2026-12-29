package workercheck

import "testing"

func TestRepeatedReplacementAndSettlement(t *testing.T) {
	v := newVectorWorld(t, "w1")
	w := v.open()
	v.serve(w)
	l := v.link(w)
	r := vectorAsk("s1", "standard")
	for g := int64(1); g <= 7; g++ {
		doc, _ := v.made(UnderOrder, 4, r, g, int(g))
		if made, err := w.CreateUnderOrder(l, doc, r, vectorNow); err != nil || made.Repeat {
			t.Fatalf("create %d = %+v, %v", g, made, err)
		}
		if g == 6 {
			w = v.open()
			l = v.link(w)
		}
		if made, err := w.CreateUnderOrder(l, doc, r, vectorNow); err != nil || !made.Repeat {
			t.Fatalf("replay %d = %+v, %v", g, made, err)
		}
		if g > 1 {
			wantRefusal(t, "earlier retirement", w.Destroy(l, "s1", g-1), ErrGeneration)
			if err := w.Settle(l, "s1", g-1); err != nil {
				t.Fatal(err)
			}
			wantRefusal(t, "repeat settlement", w.Settle(l, "s1", g-1), ErrNoSuchSession)
		}
		if rec, err := w.VM(l, "s1"); err != nil || rec.Generation != g || len(w.state.Ended) != 0 {
			t.Fatalf("after generation %d got %+v, %v and %d ended", g, rec, err, len(w.state.Ended))
		}
	}
	if err := w.Destroy(l, "s1", 7); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, "repeat retirement", w.Destroy(l, "s1", 7), ErrNoSuchSession)
	if err := w.Settle(l, "s1", 7); err != nil {
		t.Fatal(err)
	}
	w = v.open()
	stale, _ := v.made(UnderOrder, 4, r, 7, 8)
	_, err := w.CreateUnderOrder(v.link(w), stale, r, vectorNow)
	wantRefusal(t, "settled generation", err, ErrGrant)
}
