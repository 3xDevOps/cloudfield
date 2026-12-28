package envname

import "testing"

func TestGet(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"neither", map[string]string{}, ""},
		{"old only", map[string]string{"CLOUDFIELD_X": "old"}, "old"},
		{"new only", map[string]string{"CLOUDFIELD_X": "new"}, "new"},
		{"both: new wins", map[string]string{"CLOUDFIELD_X": "old", "CLOUDFIELD_X": "new"}, "new"},
		{"empty new falls back", map[string]string{"CLOUDFIELD_X": "old", "CLOUDFIELD_X": ""}, "old"},
		{"empty old, new set", map[string]string{"CLOUDFIELD_X": "", "CLOUDFIELD_X": "new"}, "new"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(name string) string { return tc.env[name] }
			if got := Get(getenv, "CLOUDFIELD_X"); got != tc.want {
				t.Fatalf("Get = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGetenv(t *testing.T) {
	t.Setenv("CLOUDFIELD_ENVNAME_TEST", "old")
	t.Setenv("CLOUDFIELD_ENVNAME_TEST", "new")
	if got := Getenv("CLOUDFIELD_ENVNAME_TEST"); got != "new" {
		t.Fatalf("Getenv = %q, want new", got)
	}
	t.Setenv("CLOUDFIELD_ENVNAME_TEST", "")
	if got := Getenv("CLOUDFIELD_ENVNAME_TEST"); got != "old" {
		t.Fatalf("Getenv with an empty CLOUDFIELD_ name = %q, want old", got)
	}
}

func TestLegacy(t *testing.T) {
	t.Setenv("CLOUDFIELD_ENVNAME_TEST", "old")
	t.Setenv("CLOUDFIELD_ENVNAME_TEST", "new")
	if got := Legacy("CLOUDFIELD_ENVNAME_TEST"); got != "old" {
		t.Fatalf("Legacy = %q, want old: an image older than v0.8.7 reads only the CLOUDFIELD_ name", got)
	}
}

func TestSetName(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"neither", map[string]string{}, "CLOUDFIELD_X"},
		{"old only", map[string]string{"CLOUDFIELD_X": "1"}, "CLOUDFIELD_X"},
		{"new only", map[string]string{"CLOUDFIELD_X": "1"}, "CLOUDFIELD_X"},
		{"both", map[string]string{"CLOUDFIELD_X": "1", "CLOUDFIELD_X": "1"}, "CLOUDFIELD_X"},
		{"empty new, old set", map[string]string{"CLOUDFIELD_X": "1", "CLOUDFIELD_X": ""}, "CLOUDFIELD_X"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(name string) string { return tc.env[name] }
			if got := SetName(getenv, "CLOUDFIELD_X"); got != tc.want {
				t.Fatalf("SetName = %q, want %q", got, tc.want)
			}
		})
	}
}
