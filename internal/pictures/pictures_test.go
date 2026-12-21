package pictures

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/3xDevOps/cloudfield/internal/attribution"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/forgetest"
	"github.com/3xDevOps/cloudfield/internal/store"
	"github.com/3xDevOps/cloudfield/internal/store/storetest"
)

type env struct {
	db       *store.DB
	forge    *forgetest.Forge
	svc      *Service
	changed  events.Subscription
	ann, ben domain.MemberID
}

// newEnv is a service whose requests reach only the fake forge, with ann
// and ben, who sign in with GitHub accounts 101 and 102.
func newEnv(t *testing.T) *env {
	t.Helper()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "aether.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus, err := events.NewInProc(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	sub, err := bus.Subscribe(t.Context(), events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeMemberChanged}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	e := &env{db: db, forge: forgetest.New(t), changed: sub}
	e.svc = New(db, bus, e.forge.Transport())
	t.Cleanup(func() { _ = e.svc.Close() })
	e.ann, e.ben = e.member(t, "ann", "101"), e.member(t, "ben", "102")
	return e
}

func (e *env) member(t *testing.T, name, githubID string) domain.MemberID {
	t.Helper()
	m := &domain.Member{DisplayName: name, Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if err := e.db.BindIdentity(t.Context(), &domain.Identity{Member: m.ID, Provider: "github", Subject: githubID}); err != nil {
		t.Fatal(err)
	}
	return m.ID
}

func encode(t *testing.T, c color.Color, enc func(*bytes.Buffer, image.Image) error) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 96, 96))
	for y := range 96 {
		for x := range 96 {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := enc(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func pngOf(t *testing.T, c color.Color) []byte {
	return encode(t, c, func(b *bytes.Buffer, img image.Image) error { return png.Encode(b, img) })
}

// bomb is a PNG a few dozen bytes long whose header claims 100000x100000
// pixels, 40 GB to decode.
func bomb(t *testing.T) []byte {
	b := pngOf(t, color.Black)
	binary.BigEndian.PutUint32(b[16:], 100000)
	binary.BigEndian.PutUint32(b[20:], 100000)
	binary.BigEndian.PutUint32(b[29:], crc32.ChecksumIEEE(b[12:29]))
	return b
}

func (e *env) wantChanged(t *testing.T, member domain.MemberID, picture string) {
	t.Helper()
	select {
	case ev := <-e.changed.Events():
		p := ev.Payload.(events.MemberChangedPayload)
		if p.MemberID != member || p.Picture != picture || p.Color == "" || ev.WorkspaceID != events.ServerScope {
			t.Fatalf("member.changed = %+v under %s, want %s's picture %s under the server scope", p, ev.WorkspaceID, member, picture)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no member.changed")
	}
}

func (e *env) wantQuiet(t *testing.T) {
	t.Helper()
	select {
	case ev := <-e.changed.Events():
		t.Fatalf("unexpected member.changed %+v", ev.Payload)
	default:
	}
}

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// A member's picture comes from the avatar host by their account id, with
// no credential; its hues draw their colors, every member who sees them
// hears of it, and an unchanged picture is a 304 that changes nothing.
func TestAMembersPictureDrawsTheirColors(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	blue := pngOf(t, color.NRGBA{40, 90, 230, 255})
	e.forge.SetAvatar(101, forgetest.Avatar{Body: blue, ETag: `"blue-1"`, Header: http.Header{"Content-Type": {"image/png"}}})
	before, err := e.db.GetMember(ctx, e.ann)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.svc.Refresh(ctx, e.ann); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	e.wantChanged(t, e.ann, hash(blue)[:12])
	p, err := e.db.MemberPicture(ctx, e.ann)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(p.Bytes, blue) || p.ContentType != "image/png" || p.SHA256 != hash(blue) || p.ETag != `"blue-1"` ||
		p.GitHubID != 101 || p.LastError != "" || p.CheckedAt.IsZero() || len(p.Hues) != 1 {
		t.Fatalf("picture = %+v", p)
	}
	ann, err := e.db.GetMember(ctx, e.ann)
	if err != nil {
		t.Fatal(err)
	}
	ben, err := e.db.GetMember(ctx, e.ben)
	if err != nil {
		t.Fatal(err)
	}
	inputs := []attribution.MemberInput{{ID: string(e.ann), Candidates: p.Hues}, {ID: string(e.ben), Fixed: ben.Color}}
	want := attribution.Assign(inputs, attribution.Light)[0]
	inputs[1].Fixed = ben.ColorDark
	wantDark := attribution.Assign(inputs, attribution.Dark)[0]
	if ann.Picture != hash(blue)[:12] || ann.Color != want || ann.ColorDark != wantDark || ann.Color == before.Color {
		t.Fatalf("ann = %+v, want picture %s and %s and %s drawn from it (was %s)", ann, hash(blue)[:12], want, wantDark, before.Color)
	}
	requests := e.forge.Requests()
	if len(requests) != 1 || requests[0].Host != "avatars.githubusercontent.com" || requests[0].Path != "/u/101" ||
		requests[0].Query != "s=96&v=4" || requests[0].Authorization != "" {
		t.Fatalf("requests = %+v, want one GET of /u/101?s=96&v=4 from the avatar host with no credential", requests)
	}

	if failed, err := e.svc.member(ctx, e.ann); failed != nil || err != nil {
		t.Fatalf("the same picture again: %v %v", failed, err)
	}
	if got := e.forge.Requests(); len(got) != 2 || got[1].Status != http.StatusNotModified {
		t.Fatalf("requests = %+v, want a conditional request answered 304", got)
	}
	e.wantQuiet(t)
	if again, err := e.db.MemberPicture(ctx, e.ann); err != nil || again.SHA256 != p.SHA256 || !again.CheckedAt.After(p.CheckedAt) {
		t.Fatalf("after a 304 = %+v %v, want the same picture checked again", again, err)
	}
}

// A grey picture is a picture, and the member's color stays the one
// their account's hash draws.
func TestAGreyPictureKeepsTheAccountColor(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	grey := pngOf(t, color.Gray{128})
	e.forge.SetAvatar(101, forgetest.Avatar{Body: grey})
	before, err := e.db.GetMember(t.Context(), e.ann)
	if err != nil {
		t.Fatal(err)
	}
	if failed, err := e.svc.member(t.Context(), e.ann); failed != nil || err != nil {
		t.Fatalf("member: %v %v", failed, err)
	}
	e.wantChanged(t, e.ann, hash(grey)[:12])
	if after, err := e.db.GetMember(t.Context(), e.ann); err != nil || after.Color != before.Color || after.ColorDark != before.ColorDark {
		t.Fatalf("ann = %+v %v, want the colors from before (%s %s)", after, err, before.Color, before.ColorDark)
	}
}

// Every limit refuses a picture before it is kept: more than 1 MiB, a type
// other than PNG, JPEG, GIF or WebP by its content, and more than
// 4096x4096 pixels, read before decoding. GitHub's answer is recorded and
// the next sweep waits a day.
func TestPictureLimits(t *testing.T) {
	t.Parallel()
	big := append(pngOf(t, color.White), bytes.Repeat([]byte{0}, 1<<20)...)
	for name, c := range map[string]struct {
		avatar forgetest.Avatar
		want   string
	}{
		"oversize":   {forgetest.Avatar{Body: big}, "larger than 1 MiB"},
		"wrong type": {forgetest.Avatar{Body: []byte("<svg xmlns='http://www.w3.org/2000/svg'><script>alert(1)</script></svg>"), Header: http.Header{"Content-Type": {"image/png"}}}, "not PNG, JPEG, GIF or WebP"},
		"bomb":       {forgetest.Avatar{Body: bomb(t)}, "100000x100000 pixels, more than 4096x4096"},
		"missing":    {forgetest.Avatar{Status: http.StatusNotFound}, "GitHub answered 404 Not Found"},
		"redirect":   {forgetest.Avatar{Status: http.StatusFound, Header: http.Header{"Location": {"https://example.com/a.png"}}}, "GitHub answered 302 Found"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.forge.SetAvatar(101, c.avatar)
			failed, err := e.svc.member(t.Context(), e.ann)
			if err != nil || failed == nil || !strings.Contains(failed.Error(), c.want) {
				t.Fatalf("member = %v %v, want %q", failed, err, c.want)
			}
			p, err := e.db.MemberPicture(t.Context(), e.ann)
			if err != nil || p.SHA256 != "" || len(p.Bytes) != 0 || p.LastError != failed.Error() || p.CheckedAt.IsZero() {
				t.Fatalf("picture = %+v %v, want none, with the failure recorded", p, err)
			}
			e.wantQuiet(t)
			if n := len(e.forge.Requests()); n != 1 {
				t.Fatalf("the forge saw %d requests, want 1: no redirect is followed", n)
			}
		})
	}
}

// JPEG and GIF pictures are kept as GitHub sent them, with their type.
func TestPictureTypes(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	red := color.NRGBA{220, 40, 50, 255}
	for id, c := range map[int64]struct {
		body []byte
		kind string
	}{
		101: {encode(t, red, func(b *bytes.Buffer, img image.Image) error { return jpeg.Encode(b, img, nil) }), "image/jpeg"},
		102: {encode(t, red, func(b *bytes.Buffer, img image.Image) error { return gif.Encode(b, img, nil) }), "image/gif"},
	} {
		e.forge.SetAvatar(id, forgetest.Avatar{Body: c.body})
		member := map[int64]domain.MemberID{101: e.ann, 102: e.ben}[id]
		if failed, err := e.svc.member(t.Context(), member); failed != nil || err != nil {
			t.Fatalf("%s: %v %v", c.kind, failed, err)
		}
		if p, err := e.db.MemberPicture(t.Context(), member); err != nil || p.ContentType != c.kind || !bytes.Equal(p.Bytes, c.body) || len(p.Hues) == 0 {
			t.Fatalf("%s picture = %+v %v", c.kind, p, err)
		}
	}
}

// A 429 makes the server ask GitHub nothing until its Retry-After; a 5xx
// without one waits a minute, then twice as long. Neither counts as
// GitHub's answer, so the next sweep asks again.
func TestBusyGitHubIsAskedAgainOnlyLater(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	e.forge.SetAvatar(101, forgetest.Avatar{Status: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"120"}}})
	start := time.Now()
	failed, err := e.svc.member(ctx, e.ann)
	var busy *busyError
	if err != nil || !errors.As(failed, &busy) || !strings.Contains(failed.Error(), "GitHub answered 429 Too Many Requests") ||
		busy.until.Before(start.Add(119*time.Second)) || busy.until.After(time.Now().Add(120*time.Second)) {
		t.Fatalf("member = %v %v, want a 429 waited on for 120 seconds", failed, err)
	}
	if p, err := e.db.MemberPicture(ctx, e.ann); err != nil || !p.CheckedAt.IsZero() || p.LastError != failed.Error() {
		t.Fatalf("picture = %+v %v, want the failure recorded and no answer", p, err)
	}
	if failed, _ = e.svc.member(ctx, e.ben); failed == nil || !strings.Contains(failed.Error(), "GitHub asked the server to wait") {
		t.Fatalf("ben while waiting = %v", failed)
	}
	if n := len(e.forge.Requests()); n != 1 {
		t.Fatalf("the forge saw %d requests, want none while waiting", n)
	}

	e.forge.SetAvatar(101, forgetest.Avatar{Status: http.StatusServiceUnavailable})
	e.svc.wait = 0
	for _, wait := range []time.Duration{time.Minute, 2 * time.Minute} {
		e.svc.until = time.Time{}
		start = time.Now()
		if failed, _ = e.svc.member(ctx, e.ann); !errors.As(failed, &busy) || busy.until.Sub(start) < wait || busy.until.Sub(start) > wait+time.Second {
			t.Fatalf("503 = %v, want a wait of %s", failed, wait)
		}
	}
}

// reply is an answer of status with header and body.
func reply(status int, header http.Header, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Status: strconv.Itoa(status) + " " + http.StatusText(status),
		Header: header, Body: io.NopCloser(bytes.NewReader(body))}
}

// answer answers each request with its result.
type answer func(*http.Request) (*http.Response, error)

func (a answer) RoundTrip(r *http.Request) (*http.Response, error) { return a(r) }

// A 403 that says no request is left is GitHub's rate limit: the server
// asks nothing until its X-RateLimit-Reset, and asks about the owner again
// at the next sweep.
func TestGitHubsRateLimitIsWaitedOn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	reset := time.Now().Add(40 * time.Minute).Truncate(time.Second)
	header := http.Header{}
	header.Set("X-RateLimit-Remaining", "0")
	header.Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
	requests := 0
	svc := New(e.db, e.svc.bus, answer(func(*http.Request) (*http.Response, error) {
		requests++
		return reply(http.StatusForbidden, header, nil), nil
	}))
	t.Cleanup(func() { _ = svc.Close() })
	for _, owner := range []string{"octocat", "other-owner"} {
		if err := svc.owner(t.Context(), owner, false); err != nil {
			t.Fatal(err)
		}
	}
	if requests != 1 || !svc.until.Equal(reset) {
		t.Fatalf("GitHub was asked %d times and is asked again at %s, want once and at %s", requests, svc.until, reset)
	}
	if p, err := e.db.OwnerPicture(t.Context(), "octocat"); err != nil || !p.CheckedAt.IsZero() || !strings.Contains(p.LastError, "GitHub answered 403 Forbidden") {
		t.Fatalf("owner picture = %+v %v, want the 403 recorded and no answer", p, err)
	}
}

// stall answers no request; with headers, it sends a 200's headers and
// none of its body.
type stall struct{ headers bool }

func (s stall) RoundTrip(r *http.Request) (*http.Response, error) {
	if s.headers {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: stalledBody{r.Context()}}, nil
	}
	<-r.Context().Done()
	return nil, r.Context().Err()
}

type stalledBody struct{ ctx context.Context }

func (b stalledBody) Read([]byte) (int, error) {
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (stalledBody) Close() error { return nil }

// A request GitHub does not answer in full in 5 seconds, before or after
// its headers, is given up and waited on like a busy answer, twice as long
// as the last; one the caller gave up on waits for nothing.
func TestASilentGitHubTimesOut(t *testing.T) {
	t.Parallel()
	for name, headers := range map[string]bool{"no headers": false, "no body": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc := New(nil, nil, stall{headers})
			if svc.client.Timeout != 5*time.Second {
				t.Fatalf("timeout = %s, want 5s", svc.client.Timeout)
			}
			svc.client.Timeout = 50 * time.Millisecond
			svc.wait = time.Minute
			start := time.Now()
			_, err := svc.get(t.Context(), "https://avatars.githubusercontent.com/u/101", "")
			var busy *busyError
			if !errors.As(err, &busy) || !errors.Is(err, context.DeadlineExceeded) || busy.until.Before(start.Add(2*time.Minute)) {
				t.Fatalf("get = %v, want a timeout waited on for 2 minutes", err)
			}

			svc = New(nil, nil, stall{headers})
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			if _, err = svc.get(ctx, "https://avatars.githubusercontent.com/u/101", ""); err == nil || errors.As(err, &busy) || !svc.until.IsZero() {
				t.Fatalf("get the caller gave up on = %v, want its error and no wait", err)
			}
		})
	}
}

// Two refreshes of one member at once ask GitHub once; two members'
// refreshes at once both draw colors kept apart.
func TestTwoRefreshesAtOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	sky := pngOf(t, color.NRGBA{110, 170, 230, 255})
	e.forge.SetAvatar(101, forgetest.Avatar{Body: sky})
	e.forge.SetAvatar(102, forgetest.Avatar{Body: pngOf(t, color.NRGBA{90, 150, 220, 255})})
	refresh := func(members ...domain.MemberID) []error {
		errs := make([]error, len(members))
		var wg sync.WaitGroup
		for i, m := range members {
			wg.Go(func() { errs[i] = e.svc.Refresh(t.Context(), m) })
		}
		wg.Wait()
		return errs
	}
	errs := refresh(e.ann, e.ann)
	if (errs[0] == nil) == (errs[1] == nil) || !strings.Contains(errors.Join(errs...).Error(), "refresh it again after") {
		t.Fatalf("two refreshes of ann = %v, want one done and one refused", errs)
	}
	if errs = refresh(e.ben); errs[0] != nil {
		t.Fatal(errs[0])
	}
	if n := len(e.forge.Requests()); n != 2 {
		t.Fatalf("the forge saw %d requests, want one per member", n)
	}
	ann, err := e.db.GetMember(t.Context(), e.ann)
	if err != nil {
		t.Fatal(err)
	}
	ben, err := e.db.GetMember(t.Context(), e.ben)
	if err != nil {
		t.Fatal(err)
	}
	if d := attribution.Distance(ann.Color, ben.Color); d < attribution.MinDistance || ann.Picture == "" || ben.Picture == "" {
		t.Fatalf("ann %s and ben %s are %.3f apart", ann.Color, ben.Color, d)
	}
}

// held hands the test a channel for each request, on which it answers.
type held chan chan *http.Response

func (h held) RoundTrip(r *http.Request) (*http.Response, error) {
	answer := make(chan *http.Response, 1)
	select {
	case h <- answer:
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	select {
	case resp := <-answer:
		return resp, nil
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

// A fetch GitHub fails after a refresh of the same picture stored a new
// one leaves the new one: no fetch starts while another is under way.
func TestAFailedFetchKeepsALaterPicture(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := make(held)
	svc := New(e.db, e.svc.bus, h)
	t.Cleanup(func() { _ = svc.Close() })
	blue := pngOf(t, color.NRGBA{40, 90, 230, 255})
	swept, refreshed := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := svc.member(t.Context(), e.ann)
		swept <- err
	}()
	sweep := <-h
	go func() { refreshed <- svc.Refresh(t.Context(), e.ann) }()
	select {
	case refresh := <-h:
		refresh <- reply(http.StatusOK, nil, blue)
		if err := <-refreshed; err != nil {
			t.Fatal(err)
		}
		sweep <- reply(http.StatusNotFound, nil, nil)
	case <-time.After(500 * time.Millisecond):
		sweep <- reply(http.StatusNotFound, nil, nil)
		(<-h) <- reply(http.StatusOK, nil, blue)
		if err := <-refreshed; err != nil {
			t.Fatal(err)
		}
	}
	if err := <-swept; err != nil {
		t.Fatal(err)
	}
	if ann, err := e.db.GetMember(t.Context(), e.ann); err != nil || ann.Picture != hash(blue)[:12] {
		t.Fatalf("ann = %+v %v, want the refreshed picture %s", ann, err, hash(blue)[:12])
	}
}

// A 429's Retry-After holds for a fetch that was waiting to ask GitHub
// while the 429 was on its way: it asks nothing.
func TestRetryAfterHoldsForAWaitingFetch(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	h := make(held)
	svc := New(e.db, e.svc.bus, h)
	t.Cleanup(func() { _ = svc.Close() })
	done := make(chan error, 2)
	go func() {
		_, err := svc.member(t.Context(), e.ann)
		done <- err
	}()
	first := <-h
	go func() { done <- svc.owner(t.Context(), "octocat", true) }()
	start := time.Now()
	limited := reply(http.StatusTooManyRequests, http.Header{"Retry-After": {"3600"}}, nil)
	pending := 2
	select {
	case second := <-h:
		first <- limited
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		pending--
		second <- reply(http.StatusServiceUnavailable, nil, nil)
	case <-time.After(500 * time.Millisecond):
		first <- limited
	}
	for range pending {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if svc.until.Before(start.Add(59 * time.Minute)) {
		t.Fatalf("GitHub is asked again at %s, want an hour after the 429", svc.until)
	}
	if p, err := e.db.OwnerPicture(t.Context(), "octocat"); err != nil || !strings.Contains(p.LastError, "GitHub asked the server to wait") {
		t.Fatalf("octocat's picture = %+v %v, want no request while GitHub asked to wait", p, err)
	}
}

// A workspace's icon changes in the background, only after GitHub
// answered about its owner, even when the server has the owner's picture
// for another workspace; every member who reaches a workspace hears of
// each new icon, and of an owner's changed picture in each of that
// owner's workspaces.
func TestWorkspaceIconsAreAnnounced(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	sub, err := e.svc.bus.Subscribe(ctx, events.SubscribeOptions{Filter: events.Filter{Types: []events.Type{events.TypeWorkspaceIconChanged}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sub.Close() })
	icons := func(n int) map[domain.WorkspaceID]string {
		t.Helper()
		got := map[domain.WorkspaceID]string{}
		for range n {
			select {
			case ev := <-sub.Events():
				got[ev.WorkspaceID] = ev.Payload.(events.WorkspaceIconChangedPayload).Icon
			case <-time.After(5 * time.Second):
				t.Fatalf("workspace.icon.changed = %v, want %d", got, n)
			}
		}
		return got
	}
	octo := pngOf(t, color.NRGBA{20, 160, 80, 255})
	e.forge.SetAvatar(forgetest.UserID, forgetest.Avatar{Body: octo})
	app := &domain.Workspace{Name: "app", Origin: "https://github.com/octocat/app"}
	site := &domain.Workspace{Name: "site", Origin: "git@github.com:octocat/site.git"}
	for _, w := range []*domain.Workspace{app, site} {
		if err = e.db.CreateWorkspace(ctx, w); err != nil {
			t.Fatal(err)
		}
	}

	if err = e.svc.Workspace(ctx, app.ID); err != nil {
		t.Fatal(err)
	}
	if got := icons(1); got[app.ID] != hash(octo)[:12] {
		t.Fatalf("app's icon from the background = %v, want %s", got, hash(octo)[:12])
	}
	if err = e.svc.Workspace(ctx, site.ID); err != nil {
		t.Fatal(err)
	}
	if got := icons(1); got[site.ID] != hash(octo)[:12] {
		t.Fatalf("site's icon = %v, want %s", got, hash(octo)[:12])
	}
	asked := 0
	for _, r := range e.forge.Requests() {
		if r.Path == "/users/octocat" {
			asked++
		}
	}
	if asked != 2 {
		t.Fatalf("GitHub was asked about octocat %d times before site's icon changed, want once for each workspace", asked)
	}

	p, err := e.db.OwnerPicture(ctx, "octocat")
	if err != nil {
		t.Fatal(err)
	}
	p.CheckedAt = p.CheckedAt.Add(-stale)
	if _, err = e.db.StoreOwnerPicture(ctx, "octocat", p); err != nil {
		t.Fatal(err)
	}
	moved := pngOf(t, color.NRGBA{200, 60, 40, 255})
	e.forge.SetAvatar(forgetest.UserID, forgetest.Avatar{Body: moved})
	e.svc.sweep(ctx)
	if got := icons(2); got[app.ID] != hash(moved)[:12] || got[site.ID] != hash(moved)[:12] {
		t.Fatalf("icons after the owner's picture changed = %v, want both %s", got, hash(moved)[:12])
	}
}

// A workspace's icon is its GitHub owner's picture, by the owner's id that
// GitHub's API gives without a credential; a workspace off github.com has
// none and asks GitHub nothing. A sweep asks only about what GitHub has
// not answered about in the last day, and never about a member whose
// sign-in names no numeric account.
func TestSweepFetchesWorkspaceIconsAndStalePictures(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	ctx := t.Context()
	octo := pngOf(t, color.NRGBA{20, 160, 80, 255})
	e.forge.SetAvatar(forgetest.UserID, forgetest.Avatar{Body: octo})
	e.forge.SetAvatar(101, forgetest.Avatar{Body: pngOf(t, color.White)})
	e.forge.SetAvatar(102, forgetest.Avatar{Body: pngOf(t, color.White)})
	key, err := ssh.NewPublicKey(ed25519.PublicKey(make([]byte, ed25519.PublicKeySize)))
	if err != nil {
		t.Fatal(err)
	}
	if err = storetest.GitHubMember(ctx, e.db, &domain.Member{DisplayName: "seeded", Role: domain.RoleCollaborator}, key); err != nil {
		t.Fatal(err)
	}
	var ws []*domain.Workspace
	for i, origin := range []string{"https://github.com/Octocat/app.git", "git@github.com:octocat/site.git", "https://gitlab.com/octocat/app", ""} {
		w := &domain.Workspace{Name: []string{"app", "site", "lab", "local"}[i], Origin: origin}
		if err = e.db.CreateWorkspace(ctx, w); err != nil {
			t.Fatal(err)
		}
		ws = append(ws, w)
	}
	e.svc.sweep(ctx)
	e.forge.ExpectOnly(t, forgetest.Route(http.MethodGet, "/u/101"), forgetest.Route(http.MethodGet, "/u/102"),
		forgetest.Route(http.MethodGet, "/users/octocat"), forgetest.Route(http.MethodGet, "/u/1"))
	if n := len(e.forge.Requests()); n != 4 {
		t.Fatalf("the sweep made %d requests, want 4", n)
	}
	for _, r := range e.forge.Requests() {
		if r.Authorization != "" {
			t.Errorf("%s %s carried a credential", r.Method, r.Path)
		}
	}
	for i, w := range ws {
		got, gerr := e.db.GetWorkspace(ctx, w.ID)
		if gerr != nil {
			t.Fatal(gerr)
		}
		if want := map[bool]string{true: hash(octo)[:12]}[i < 2]; got.Icon != want {
			t.Errorf("%s icon = %q, want %q", w.Origin, got.Icon, want)
		}
	}
	e.forge.ResetRequests()
	e.svc.sweep(ctx)
	if got := e.forge.Requests(); len(got) != 0 {
		t.Fatalf("a second sweep made requests %+v, want none within a day", got)
	}

	if err = e.db.SetWorkspaceOrigin(ctx, ws[0].ID, "https://github.com/nobody-here/app"); err != nil {
		t.Fatal(err)
	}
	w, err := e.db.GetWorkspace(ctx, ws[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.svc.workspaces(ctx, []*domain.Workspace{w}); err != nil {
		t.Fatal(err)
	}
	if w, err = e.db.GetWorkspace(ctx, ws[0].ID); err != nil || w.Icon != "" {
		t.Fatalf("icon of an owner GitHub does not have = %+v %v", w, err)
	}
	if p, perr := e.db.OwnerPicture(ctx, "nobody-here"); perr != nil || !strings.Contains(p.LastError, "GitHub answered 404 Not Found") {
		t.Fatalf("owner picture = %+v %v, want GitHub's 404 recorded", p, perr)
	}

	for _, w := range ws[:2] {
		if err = e.db.SetWorkspaceOrigin(ctx, w.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	e.svc.sweep(ctx)
	for _, owner := range []string{"octocat", "nobody-here"} {
		if _, err = e.db.OwnerPicture(ctx, owner); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("%s's picture after no workspace names it = %v, want it deleted", owner, err)
		}
	}
}
