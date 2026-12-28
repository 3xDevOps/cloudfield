package runtime

import (
	"bytes"
	"log/slog"
	"slices"
	"strings"
	"testing"
)

// The registry refuses the approved cloudfield-* name: the session starts from
// its cloudfield-* twin pulled at the signed digest, never by tag, and the log
// keeps the refusal.
func TestImageUserPullsTheLegacyNameAtTheDigestWhenTheNewNameIsRefused(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	d, f := newImageDaemon(t, releaseAliases)
	f.denied[cloudfieldStandard] = refused
	user, err := d[0].ImageUser(t.Context(), cloudfieldStandard)
	if err != nil || user != "1000:1000" {
		t.Fatalf("ImageUser(%s) = %q, %v", cloudfieldStandard, user, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.Equal(f.pulls, []string{cloudfieldStandard, cloudfieldStandardAtRelease}) {
		t.Fatalf("pulls = %v; want %s, then %s", f.pulls, cloudfieldStandard, cloudfieldStandardAtRelease)
	}
	if f.local[cloudfieldStandard] != "sha256:standard" || f.local[cloudfieldStandard] != "sha256:standard" {
		t.Fatalf("local tags = %v; want both names on the image", f.local)
	}
	logged := out.String()
	if strings.Count(logged, "the old name at the same digest is used instead") != 1 || !strings.Contains(logged, refused) || !strings.Contains(logged, cloudfieldStandard) || !strings.Contains(logged, cloudfieldStandardAtRelease) {
		t.Fatalf("log = %q; want one line with %q, %s and %s", logged, refused, cloudfieldStandard, cloudfieldStandardAtRelease)
	}
}

// Docker reports a refusal that comes after the first progress line inside
// the HTTP 200 stream.
func TestImageUserFallsBackWhenTheRefusalIsInThePullStream(t *testing.T) {
	t.Parallel()
	d, f := newImageDaemon(t, releaseAliases)
	f.streamed[cloudfieldStandard] = refused
	if user, err := d[0].ImageUser(t.Context(), cloudfieldStandard); err != nil || user != "1000:1000" {
		t.Fatalf("ImageUser(%s) = %q, %v", cloudfieldStandard, user, err)
	}
	d, f = newImageDaemon(t, releaseAliases)
	f.streamed[cloudfieldStandard] = refused
	f.streamed[cloudfieldStandardAtRelease] = "manifest unknown"
	_, err := d[0].ImageUser(t.Context(), cloudfieldStandard)
	for _, want := range []string{cloudfieldStandard, refused, cloudfieldStandardAtRelease, "manifest unknown"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("ImageUser error = %v; want it to name %q", err, want)
		}
	}
}

func TestImageUserKeepsThePullErrorWhenTheTagIsRefused(t *testing.T) {
	t.Parallel()
	d, f := newImageDaemon(t, releaseAliases)
	f.denied[cloudfieldStandard] = refused
	f.untaggable[cloudfieldStandard] = true
	_, err := d[0].ImageUser(t.Context(), cloudfieldStandard)
	for _, want := range []string{refused, "authorization denied by plugin"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("ImageUser error = %v; want it to name %q", err, want)
		}
	}
}

func TestImageUserNamesBothPullsWhenTheFallbackFails(t *testing.T) {
	t.Parallel()
	d, f := newImageDaemon(t, releaseAliases)
	f.denied[cloudfieldStandard] = refused
	f.denied[cloudfieldStandardAtRelease] = "manifest unknown"
	_, err := d[0].ImageUser(t.Context(), cloudfieldStandard)
	if err == nil {
		t.Fatal("ImageUser succeeded; want both pulls' errors")
	}
	for _, want := range []string{cloudfieldStandard, refused, cloudfieldStandardAtRelease, "manifest unknown"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not name %q", err, want)
		}
	}
}

// A pinned image and a server without approved pairs (a manifest without the
// cloudfield-* keys, a development build) fail on a refused pull as before.
func TestImageUserFallsBackForAnApprovedNameOnly(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		aliases []ImageAlias
		ref     string
	}{
		{"pinned", releaseAliases, "registry.example/x/cloudfield-standard:prod"},
		{"no pairs", nil, cloudfieldStandard},
	} {
		d, f := newImageDaemon(t, tc.aliases)
		f.denied[tc.ref] = refused
		_, err := d[0].ImageUser(t.Context(), tc.ref)
		if err == nil || !strings.HasPrefix(err.Error(), "runtime: pull image "+tc.ref+": ") || !strings.Contains(err.Error(), refused) || strings.Contains(err.Error(), "failed too") {
			t.Fatalf("%s: ImageUser(%s) error = %v; want the refused pull alone", tc.name, tc.ref, err)
		}
		f.mu.Lock()
		pulls := slices.Clone(f.pulls)
		f.mu.Unlock()
		if !slices.Equal(pulls, []string{tc.ref}) {
			t.Fatalf("%s: pulls = %v; want only %s", tc.name, pulls, tc.ref)
		}
	}
}
