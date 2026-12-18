package workerv1

import (
	"fmt"
	"regexp"
)

// Version is the protocol version of this package and MinVersion the
// oldest one its peers still accept.
const (
	Version    = 1
	MinVersion = 1
)

// TeamLocal is the team of a worker that serves one self-hosted controller.
const TeamLocal = "tlocal"

// The limits both sides hold a request to.
const (
	MaxLifetimeSeconds = 24 * 60 * 60
	MaxChunkBytes      = 64 << 10
	MaxWaitMillis      = 20_000
	MaxArgBytes        = 128 << 10
)

var (
	idPattern    = regexp.MustCompile(`^[0-9a-z]{1,32}$`)
	teamPattern  = regexp.MustCompile(`^(tlocal|t[a-z2-7]{12})$`)
	imagePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:-]{0,254}@sha256:[0-9a-f]{64}$`)
	userPattern  = regexp.MustCompile(`^[0-9]{1,10}:[0-9]{1,10}$`)
)

// Compatible says whether a peer that speaks version down to minVersion
// shares a protocol version with this package.
func Compatible(version, minVersion uint32) error {
	if version < MinVersion || minVersion > Version {
		return fmt.Errorf("the peer speaks worker protocol %d to %d and this side %d to %d", minVersion, version, MinVersion, Version)
	}
	return nil
}

// CheckID checks a vm_id or a process_id.
func CheckID(id string) error {
	if !idPattern.MatchString(id) {
		return fmt.Errorf("id %q is not 1 to 32 of 0-9 and a-z", id)
	}
	return nil
}

// CheckTeam checks a team key.
func CheckTeam(team string) error {
	if !teamPattern.MatchString(team) {
		return fmt.Errorf("team %q is not %s or t followed by 12 of a-z and 2-7", team, TeamLocal)
	}
	return nil
}

// CheckSpec checks what a Create asks for against the rules every worker
// holds; a worker adds its own, such as the kinds it serves and its room.
func CheckSpec(s *VMSpec) error {
	switch {
	case s == nil:
		return fmt.Errorf("a create carries the VM's spec")
	case s.GetKind() == Kind_KIND_UNSPECIFIED:
		return fmt.Errorf("the spec names no kind")
	case !imagePattern.MatchString(s.GetImage()):
		return fmt.Errorf("image %q is not name@sha256:<64 hex digits>", s.GetImage())
	case s.GetCpuMillis() < 1:
		return fmt.Errorf("cpu_millis is %d: at least 1", s.GetCpuMillis())
	case s.GetMemoryBytes() < 1:
		return fmt.Errorf("memory_bytes is %d: at least 1", s.GetMemoryBytes())
	case s.GetLifetimeSeconds() < 1 || s.GetLifetimeSeconds() > MaxLifetimeSeconds:
		return fmt.Errorf("lifetime_seconds is %d: 1 to %d", s.GetLifetimeSeconds(), MaxLifetimeSeconds)
	}
	return nil
}

// CheckStart checks a Start beyond its ids.
func CheckStart(r *StartRequest) error {
	if len(r.GetArgv()) == 0 || r.GetArgv()[0] == "" {
		return fmt.Errorf("argv names no program")
	}
	size := len(r.GetDir())
	for _, list := range [][]string{r.GetArgv(), r.GetEnv()} {
		for _, s := range list {
			size += len(s) + 1
		}
	}
	switch {
	case size > MaxArgBytes:
		return fmt.Errorf("argv, env and dir take %d bytes: at most %d", size, MaxArgBytes)
	case r.GetDir() != "" && r.GetDir()[0] != '/':
		return fmt.Errorf("dir %q is not an absolute path", r.GetDir())
	case r.GetUser() != "" && !userPattern.MatchString(r.GetUser()):
		return fmt.Errorf("user %q is not uid:gid in digits", r.GetUser())
	}
	return nil
}
