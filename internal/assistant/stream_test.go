package assistant

import (
	"io"
	"log/slog"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/acphost/acpmock"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func appendNotices(t *testing.T, s *Service, id domain.MemberID, n int) {
	t.Helper()
	l, err := acphost.OpenLog(s.logPath(id))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	for range n {
		if err := l.Append(&acphost.Item{Kind: acphost.KindNotice, Notice: &acphost.Notice{Title: "n"}}); err != nil {
			t.Fatal(err)
		}
	}
}

func goLive(t *testing.T, s *Service, id domain.MemberID) {
	t.Helper()
	fix, err := acpmock.Load("claude")
	if err != nil {
		t.Fatal(err)
	}
	agentIn, hostOut := io.Pipe()
	hostIn, agentOut := io.Pipe()
	go acpmock.New(fix).Serve(agentIn, agentOut)
	sess, err := acphost.Start(t.Context(), hostIn, hostOut, acphost.Config{LogPath: s.logPath(id), Cwd: t.TempDir(), Logger: slog.Default()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = sess.Close()
		_ = agentOut.Close()
		_ = agentIn.Close()
		<-sess.Done()
	})
	m := s.member(id)
	m.mu.Lock()
	m.sess = &session{acp: sess, ended: make(chan struct{})}
	m.mu.Unlock()
}

// firstAnswer checks the stream's first answer without and then with a live
// session: it replays from at least first, and reports the first replayed seq
// as the oldest only when older items exist.
func firstAnswer(t *testing.T, s *Service, id domain.MemberID, first int64, older bool) {
	t.Helper()
	for _, live := range []bool{false, true} {
		if live {
			goLive(t, s, id)
		}
		st, err := s.Subscribe(t.Context(), id, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		st.Cancel()
		if len(st.Replay) == 0 {
			t.Fatalf("live %v: empty replay", live)
		}
		want := int64(0)
		if older {
			want = st.Replay[0].Seq
		}
		if st.Replay[0].Seq < first || st.OldestSeq != want {
			t.Fatalf("live %v: replay from %d with oldest seq %d, want from at least %d with oldest seq %d", live, st.Replay[0].Seq, st.OldestSeq, first, want)
		}
	}
}

func TestANewConversationReportsNoOlderItems(t *testing.T) {
	s := New(Config{Dir: t.TempDir(), Store: newMemStore(), Host: &fakeHost{}})
	appendNotices(t, s, "m1", 3)
	m := s.member("m1")
	m.op.Lock()
	err := s.resetLocked(t.Context(), m, ReplaceNewConversation)
	m.op.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ensureLog(t.Context(), "m1"); err != nil {
		t.Fatal(err)
	}
	appendNotices(t, s, "m1", 5)
	firstAnswer(t, s, "m1", 4, false)
}

func TestAConversationLongerThanAReplayReportsItsOldestSeq(t *testing.T) {
	s := New(Config{Dir: t.TempDir(), Store: newMemStore(), Host: &fakeHost{}})
	appendNotices(t, s, "m1", acphost.ReplayWindow+50)
	firstAnswer(t, s, "m1", 51, true)
	page, err := s.History("m1", 51, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 50 || page.Items[0].Seq != 1 {
		t.Fatalf("history before the replay = %d items, want the 50 before it", len(page.Items))
	}
}
