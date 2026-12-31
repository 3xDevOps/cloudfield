package vm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/coordtransport"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

// Files in a VM's directory, <data dir>/vm/<creation key>/.
const (
	recordFile  = "vm.json"
	launchFile  = "launch.json"
	apiSocket   = "api.sock"
	vsockSocket = "vsock.sock"
	fsSocket    = "fs.sock"
	homeSocket  = "home.sock"
	shareDir    = "share"
	helperImage = "helper.img"
	rootDisk    = "root.img"
	rootCopy    = "root-copy.img"
	browserDisk = "browser.img"
	dataDisk    = "data.img"
	cacheDisk   = "cache.img"
	// stateDiskFile is the session's state disk, in the directory its state
	// mounts name.
	stateDiskFile = "disk.img"
	consoleLog    = "console.log"
	consolePipe   = "console.pipe"
	eventsFile    = "events.json"
	monitorLog    = "monitor.log"
	monitorExit   = "monitor.exit"
	// homeLocksFile is the file service's "1" while the VM holds a home
	// file lock, "0" while it holds none.
	homeLocksFile = "home-locks"
	snapshotDir   = "snapshot"
	// nextSnapshotDir is where a save writes, and after its rename what it
	// replaced; usedSnapshotDir is what a wake of an older release left.
	// Outside a save both are leftovers.
	nextSnapshotDir = "snapshot.next"
	usedSnapshotDir = "snapshot.used"
)

// offline is the Net of a VM with no network device.
const offline = -1

// keyPattern keeps a creation key usable as a directory, a systemd unit name
// and a guest hostname.
var keyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// record is everything a VM needs to boot again and to answer Inspect
// without reaching the guest. Env is the image's environment overlaid with
// the spec's, which is what a container reports.
type record struct {
	Key string `json:"key"`
	// Instance is a random name this VM alone has, fixed when it is made,
	// for a VM made on disks of its own, including a worker terminal.
	Instance string `json:"instance,omitempty"`
	// Kind is the vmkind the VM was made as; empty in a record written
	// before VMs kept it.
	Kind vmkind.Kind `json:"kind,omitempty"`
	// CreationKey is the spec's, which a VM of one of the kinds names
	// differently.
	CreationKey  string          `json:"creation_key,omitempty"`
	Fingerprint  string          `json:"fingerprint,omitempty"`
	Image        string          `json:"image"`
	Base         vmimage.Base    `json:"base"`
	Root         vmimage.Disk    `json:"root"`
	Data         vmimage.Disk    `json:"data"`
	Cache        vmimage.Disk    `json:"cache,omitzero"`
	State        vmimage.Disk    `json:"state,omitzero"`
	User         string          `json:"user,omitempty"`
	Env          []string        `json:"env"`
	WorkingDir   string          `json:"working_dir,omitempty"`
	Command      []string        `json:"command"`
	TTY          bool            `json:"tty"`
	SetupScript  string          `json:"setup_script,omitempty"`
	SecretEnv    []string        `json:"secret_env,omitempty"`
	Named        *namedValues    `json:"named,omitempty"`
	NestedDocker bool            `json:"nested_docker,omitempty"`
	Sudo         bool            `json:"sudo,omitempty"`
	CPUs         int             `json:"cpus"`
	CPULimit     float64         `json:"cpu_limit,omitempty"`
	MemoryMiB    int64           `json:"memory_mib"`
	SwapMiB      int64           `json:"swap_mib,omitempty"`
	Growth       *memoryGrowth   `json:"growth,omitempty"`
	PidsLimit    int64           `json:"pids_limit,omitempty"`
	Checkouts    []runtime.Mount `json:"checkouts,omitempty"`
	Mounts       []runtime.Mount `json:"mounts,omitempty"`
	// Programs are the agent programs the VM may load from disks of their
	// own; ProgramDisks those it booted with.
	Programs       []runtime.Program `json:"programs,omitempty"`
	ProgramDisks   []programDisk     `json:"program_disks,omitempty"`
	RequireProgram bool              `json:"require_program,omitempty"`
	// CheckoutDisks are the Mounts whose checkouts live on disks of their
	// own.
	CheckoutDisks []checkoutDisk `json:"checkout_disks,omitempty"`
	// Net is the VM's network index, or offline.
	Net    int  `json:"net"`
	Egress bool `json:"egress,omitempty"`
	// HelperEnv is, per run of a helper beside the VM's session, the
	// environment of that helper's main process, which every later process
	// of the helper gets over Env: what the record of a VM of the helper's
	// own would hold as Env.
	HelperEnv map[string][]string `json:"helper_env,omitempty"`
	// HelperAddr is, per run of a helper beside the VM's session, the
	// address of helperSubnet that helper's packets leave the VM under.
	HelperAddr map[string]netip.Addr `json:"helper_addr,omitempty"`
	// UnitID is the uid and gid the VM's unit runs as, its own among the
	// VMs in the data directory; zero until its first launch by a server
	// that gives one.
	UnitID    int            `json:"unit_id,omitempty"`
	NoSwap    bool           `json:"no_swap,omitempty"`
	Lifetime  time.Duration  `json:"lifetime,omitempty"`
	EndsAt    time.Time      `json:"ends_at,omitzero"`
	OwnedDirs []string       `json:"owned_dirs,omitempty"`
	Serves    []guest.Socket `json:"serves,omitempty"`
	// Browser is the development browser's disk, attached read-only; empty
	// while its image was not built yet. A session VM takes the current
	// image's at every cold start.
	Browser      vmimage.Disk `json:"browser"`
	BrowserImage string       `json:"browser_image,omitempty"`
	BrowserEnv   []string     `json:"browser_env,omitempty"`
	// Companion is the browser companion created in the VM, if any.
	Companion *companion `json:"companion,omitempty"`
	// Booted is set once a boot was launched. Boots counts them, so a wait
	// on one boot can tell it from the next.
	Booted    bool   `json:"booted,omitempty"`
	Boots     int    `json:"boots,omitempty"`
	WakeCount uint64 `json:"wake_count,omitempty"`
	// SetupDone means a boot ran the setup script and Main started.
	SetupDone bool `json:"setup_done,omitempty"`
	// Saved means the snapshot directory holds the VM's state; the VM reads
	// as exited until Restore.
	Saved bool `json:"saved,omitempty"`
	// Resumed is when each disk the guest writes was last written before a
	// restore resumed the saved state, which matches the disks only while
	// none of those times has moved; unset until a restore resumes it.
	Resumed map[string]int64 `json:"resumed,omitempty"`
	// Helpers means a boot of the VM ran helpers beside its session. Every
	// later boot does too, whatever Config.Helpers says by then: the VM's
	// disks may hold helpers, which only such a guest places again and ends.
	Helpers bool `json:"helpers,omitempty"`
	// Frozen means Pause froze the session's processes, which stay frozen
	// through a save and restore until Resume or the next boot.
	Frozen bool `json:"frozen,omitempty"`
	// Quiesced is the instance whose paused shutdown was confirmed at
	// WakeCount. Only that export can be retried without a live guest.
	Quiesced string `json:"quiesced,omitempty"`
	// CaptureMain means the last boot ran captureMain in place of the
	// VM's command, for a capture: its guest holds nothing of the session.
	CaptureMain bool `json:"capture_main,omitempty"`
	// CacheRan means the VM ran on its cache disk since the disk last
	// became its pool's newest cache. CacheSynced means the disk holds every
	// write the guest made: the VM powered off cleanly, or was saved after
	// the guest synced.
	CacheRan    bool `json:"cache_ran,omitempty"`
	CacheSynced bool `json:"cache_synced,omitempty"`
	// CacheSeed is what the guest counted free on the cache disk before the
	// first boot on it, and CacheUse what it counted when CacheSynced was
	// last set. Equal counts mean the session added nothing to the disk.
	// Either is zero when the guest gave no count.
	CacheSeed guest.CacheUse `json:"cache_seed,omitzero"`
	CacheUse  guest.CacheUse `json:"cache_use,omitzero"`
	// CacheUnpublished keeps the cache disk out of its pool when the VM
	// stops for good: it is a spare session's, which no member has used.
	CacheUnpublished bool `json:"cache_unpublished,omitempty"`
	// ExitCode is the last boot's until the next boot exits.
	Exited   bool      `json:"exited,omitempty"`
	ExitCode int       `json:"exit_code,omitempty"`
	ExitedAt time.Time `json:"exited_at,omitzero"`
	// Lost distinguishes a VM that vanished from a Main that exited 255.
	Lost bool `json:"lost,omitempty"`
	// A job may trap SIGTERM and exit zero. Its interrupted draft stays partial.
	DraftInterrupted bool `json:"draft_interrupted,omitempty"`

	// remote is the VM this describes when it runs on another machine. No
	// such record is stored.
	remote *remoteVM
}

// session reports whether the VM runs a session: its kind says so. A
// record from before VMs kept their kind is a session's when it carries
// its run ID, the VM's key, in CLOUDFIELD_RUN_ID, as isSession matches a spec.
func (r *record) session() bool {
	if r.Kind != "" {
		return r.Kind == vmkind.Session
	}
	return runtime.EnvValue(r.Env, coordtransport.RunIDEnv) == r.Key
}

func (e *engine) dir(key string) string {
	h := e.place(key)
	return filepath.Join(h.root, h.name)
}

func (e *engine) path(key, name string) string { return filepath.Join(e.dir(key), name) }

// imagesDir is the image store's directory beside the VMs.
const imagesDir = "images"

func checkKey(key string) error {
	if !keyPattern.MatchString(key) || key == imagesDir {
		return fmt.Errorf("vm runtime: creation key %q is not a usable VM name (lowercase letters, digits and dashes)", key)
	}
	return nil
}

// recordsDir, beside the VMs' directories, holds the record the server
// reads for each VM, named by the VM's directory: no VM's unit sees it.
const recordsDir = ".records"

func (e *engine) recordPath(key string) string {
	h := e.place(key)
	return filepath.Join(h.root, recordsDir, h.name+".json")
}

// load returns runtime.ErrNotFound for a key with no VM.
func (e *engine) load(key string) (*record, error) {
	if err := checkKey(key); err != nil {
		return nil, fmt.Errorf("%w: %w", runtime.ErrNotFound, err)
	}
	data, err := os.ReadFile(e.recordPath(key))
	if errors.Is(err, fs.ErrNotExist) {
		return e.migrate(key)
	}
	if err != nil {
		return nil, fmt.Errorf("vm runtime: read VM %q: %w", key, err)
	}
	return decodeRecord(key, data)
}

func decodeRecord(key string, data []byte) (*record, error) {
	var rec record
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("vm runtime: decode VM %q: %w", key, err)
	}
	// A VM already booted before wake counts were recorded is on
	// its first known wake. Reserve the next number before it runs again.
	if rec.Booted && rec.WakeCount == 0 {
		rec.WakeCount = 1
	}
	return &rec, nil
}

// Reserve before the guest can run. A failed attempt may invalidate a
// capture, but a server restart must never revive a pre-wake receipt.
func (e *engine) reserveWake(rec *record) error {
	// A VM whose removal has begun is the VM its remover read: it never
	// runs again. Only a VM with an instance is one Release removes.
	if rec.Instance != "" {
		if _, err := os.Lstat(e.path(rec.Key, releaseFile)); !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("vm runtime: VM %s is being removed and does not run again", rec.Key)
		}
		if e.quarantining(rec.Key) {
			return fmt.Errorf("vm runtime: VM %s is being quarantined and does not run again", rec.Key)
		}
	}
	if rec.WakeCount == ^uint64(0) {
		return errors.New("vm runtime: wake counter exhausted")
	}
	rec.WakeCount++
	rec.Quiesced = ""
	if err := e.store(rec); err != nil {
		return err
	}
	if err := syncDir(filepath.Dir(e.recordPath(rec.Key))); err != nil {
		return fmt.Errorf("vm runtime: sync wake count: %w", err)
	}
	return nil
}

// store writes the record and its copy in the VM's directory, which a
// release from before recordsDir reads after a downgrade and this one never
// does. The copy goes first: a VM whose directory is gone gets no record.
func (e *engine) store(rec *record) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("vm runtime: encode VM %q: %w", rec.Key, err)
	}
	root := e.place(rec.Key).root
	if err = writeFileAtomic(root, e.path(rec.Key, recordFile), data); err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Join(root, recordsDir), 0o700); err != nil {
		return fmt.Errorf("vm runtime: write VM %q: %w", rec.Key, err)
	}
	return writeFileAtomic(root, e.recordPath(rec.Key), data)
}

// writeFileAtomic writes data to path through a temporary file made in
// tmpDir, which must be on path's filesystem. A file the server trusts in a
// VM's directory, which the VM's unit writes, gets the directory that holds
// it: no unit sees the temporary file there.
func writeFileAtomic(tmpDir, path string, data []byte) error {
	tmp, err := os.CreateTemp(tmpDir, "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("vm runtime: write %s: %w", path, err)
	}
	_, werr := tmp.Write(data)
	serr := tmp.Sync()
	cerr := tmp.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("vm runtime: write %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("vm runtime: write %s: %w", path, err)
	}
	return nil
}

func (e *engine) keys() ([]string, error) {
	folders, err := e.folders()
	if err != nil {
		return nil, err
	}
	var keys []string
	for _, key := range folders {
		_, err := os.Stat(e.recordPath(key))
		if errors.Is(err, fs.ErrNotExist) {
			_, err = os.Stat(e.path(key, recordFile))
		}
		if err == nil {
			keys = append(keys, key)
		}
	}
	return keys, nil
}
