package store

import (
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestAwakeSettingsRoundTrip(t *testing.T) {
	t.Parallel()
	d := openTestDB(t)
	ctx := t.Context()
	got, err := d.AwakeSettings(ctx)
	if err != nil || got != (domain.AwakeSettings{}) {
		t.Fatalf("settings on a new server = %+v, %v; want none set", got, err)
	}
	want := domain.AwakeSettings{
		MaxAwakeSessions: 4, MaxWaitingStarts: 12, StartWait: 90 * time.Minute, CPUFloor: 0.25, HostCPUReserve: 1.5,
		SessionSliceWeight: 300, MaxSpares: 4, StartBrakes: true,
	}
	if err = d.SetAwakeSettings(ctx, "", want); err != nil {
		t.Fatal(err)
	}
	if got, err = d.AwakeSettings(ctx); err != nil || got != want {
		t.Fatalf("settings read back = %+v, %v; want %+v", got, err, want)
	}
	if err = d.SetAwakeSettings(ctx, "mem-nobody", domain.AwakeSettings{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("set by a member who is no super admin = %v; want it refused", err)
	}
	if got, err = d.AwakeSettings(ctx); err != nil || got != want {
		t.Fatalf("settings after the refused set = %+v, %v; want them kept", got, err)
	}
}
