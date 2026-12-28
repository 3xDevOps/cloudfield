// Command aether-server is the Aether server: embedded SSH transport,
// run scheduler, and event bus in a single binary.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/3xDevOps/cloudfield/internal/acpkeeper"
	"github.com/3xDevOps/cloudfield/internal/codexapp"
	"github.com/3xDevOps/cloudfield/internal/coordcli"
	edgeagent "github.com/3xDevOps/cloudfield/internal/edge/agent"
	"github.com/3xDevOps/cloudfield/internal/egress"
	"github.com/3xDevOps/cloudfield/internal/envname"
	"github.com/3xDevOps/cloudfield/internal/gitview"
	"github.com/3xDevOps/cloudfield/internal/guest/helper"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/hosthome"
	"github.com/3xDevOps/cloudfield/internal/operator"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/runtime/vm"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/selfupdate"
	"github.com/3xDevOps/cloudfield/internal/server"
	"github.com/3xDevOps/cloudfield/internal/serverlog"
	"github.com/3xDevOps/cloudfield/internal/serversetup"
	"github.com/3xDevOps/cloudfield/internal/serverunit"
	"github.com/3xDevOps/cloudfield/internal/serverupdate"
	"github.com/3xDevOps/cloudfield/internal/version"
)

func main() {
	// First, so every argument list of a run's sudo reaches the shim.
	if filepath.Base(os.Args[0]) == "sudo" {
		os.Exit(coordcli.Sudo(os.Args[1:]))
	}
	if len(os.Args) > 1 && os.Args[1] == gitview.Command {
		os.Exit(gitview.Main(os.Args[2:]))
	}
	// The lifecycle helper must precede the aether-internal basename dispatch:
	// every run receives that read-only, version-matched staged binary.
	if len(os.Args) > 1 && os.Args[1] == "dev-exec" {
		os.Exit(devExec(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == scheduler.TerminalChildCommand {
		exitOn(scheduler.TerminalChild(os.Args[2:]))
		return
	}
	if len(os.Args) > 1 && os.Args[1] == egress.ForwardCommand {
		exitOn(egressForward(os.Args[2:]))
		return
	}
	if len(os.Args) > 1 && os.Args[1] == acpkeeper.Command {
		os.Exit(acpKeeper(os.Args[2:]))
	}
	// A session VM's kernel starts the binary as /init with this argument.
	if len(os.Args) > 1 && os.Args[1] == "guest" {
		os.Exit(helper.Main(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == vm.MonitorCommand {
		exitOn(vm.Monitor(os.Args[2:]))
		return
	}
	if len(os.Args) > 1 && os.Args[1] == hosthome.Command {
		exitOn(hosthome.Serve(os.Args[2:]))
		return
	}
	if name := filepath.Base(os.Args[0]); name == "aether-internal" || name == "cloudfield-internal" {
		os.Exit(coordcli.Main(os.Args[1:]))
	}
	if len(os.Args) < 2 {
		usage(os.Stderr)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	if cmd == "help" && len(args) > 0 {
		cmd, args = args[0], append(args[1:], "--help")
	}
	if cmd == "help" || isHelpFlag(cmd) {
		usage(os.Stdout)
		return
	}
	if os.Getenv("CLOUDFIELD_BACKUP") == "1" && (cmd == "backup" || cmd == "restore") {
		exitOn(recoveryCommand(cmd, args, os.Stdout))
		return
	}
	if h, ok := subcommandHelp[cmd]; ok && slices.ContainsFunc(args, isHelpFlag) {
		fmt.Print(named(h))
		return
	}
	switch cmd {
	case "version", "--version":
		fmt.Println(selfupdate.ServerCommand(), version.String())
	case "mcp":
		exitOn(mcp(args))
	case "report":
		report(args)
	case codexapp.Command:
		os.Exit(codexapp.Launch(args, os.Stderr))
	case "codex-prepare":
		exitOn(codexapp.Prepare(context.Background()))
	case "carry-hook":
		os.Exit(carryHook())
	case "codex-bridge":
		exitOn(codexapp.Bridge(context.Background(), os.Stdin, os.Stdout))
	case "package-exchange":
		if len(args) != 2 {
			exitOn(fmt.Errorf("usage: aether-server package-exchange <installed> <staged>"))
		}
		exitOn(harness.ExchangePackages(args[0], args[1]))
	case "serve":
		exitOn(serve(args))
	case "install":
		exitOn(install(args))
	case "mount-data":
		exitOn(serversetup.MountData())
	case "remove-data-mount":
		exitOn(removeDataMount(args))
	case "setup":
		exitOn(setup(args))
	case "sysbox":
		exitOn(sysboxCmd(args))
	case "config":
		exitOn(configCmd(args))
	case "update":
		exitOn(updateCmd(args))
	case "edge":
		exitOn(edgeCmd(args))
	case "device":
		exitOn(deviceCmd(args))
	case "member":
		exitOn(memberCmd(args))
	case "host":
		exitOn(hostCmd(args))
	case "slack":
		exitOn(slackCmd(args))
	case "dictation":
		exitOn(dictationCmd(args))
	case "vm":
		exitOn(vmCmd(args))
	case "status":
		exitOn(statusCmd(args))
	default:
		_, _ = fmt.Fprintf(os.Stderr, "%s: unknown command %q\n", errorPrefix(), cmd)
		usage(os.Stderr)
		os.Exit(2)
	}
}

func isHelpFlag(arg string) bool {
	return arg == "-h" || arg == "-help" || arg == "--help"
}

// These commands take a subcommand before their flags, so without this
// --help would be read as the subcommand or a device code.
var subcommandHelp = map[string]string{
	"config": `usage: cloudfield-server config show [--config <file>]
       cloudfield-server config path [--config <file>]
       cloudfield-server config set <key> <value> [--config <file>]
       cloudfield-server config edit [--config <file>]

show or change the options file serve reads; set and edit need root

example:
  sudo cloudfield-server config set edge-reviewer true
`,
	"status": `usage: cloudfield-server status [--config <file>]

print the machine as the server measures it before it starts or wakes a
session: memory against the floor, the memory stall, the data filesystem
against its reserve, the session VMs, the last refused launch and wake with
admission's refusal, and the counts of the last 24 hours and 14 days. It
measures memory, the stall and the data filesystem itself and never changes
the database, so it prints those while the server cannot answer
(docs/failure-handling.md)

example:
  sudo cloudfield-server status
`,
	"device": `usage: cloudfield-server device review [--config <file>]

list the devices members signed in with through the edge, and revoke them

example:
  sudo cloudfield-server device review
`,
	"dictation": `usage: cloudfield-server dictation install [--gpu] [--config <file>]
       cloudfield-server dictation status [--config <file>]
       cloudfield-server dictation remove [--config <file>]

download the pinned speech-to-text engine and model into <data-dir>/dictation,
report what is installed, or delete it (docs/dictation.md)

example:
  sudo cloudfield-server dictation install
`,
	"edge": `usage: cloudfield-server edge status [--show-server-public-key] [--config <file>]
       cloudfield-server edge claim-code [--admin <member-id>] [--config <file>]
       cloudfield-server edge trust [--config <file>]
       cloudfield-server edge move <address> [--config <file>]
       cloudfield-server edge leave [--config <file>]

status prints the edge, access policy, server id and connection; it exits 0
when connected, 3 when not connected yet, and 1 on an error;
--show-server-public-key adds the server's Ed25519 public key

move sets edge-url to another address of the same edge, once that edge
speaks edge protocol 6 or later and announces both addresses; links and
connectors made at the old address keep working (docs/edge.md)

example:
  sudo cloudfield-server edge status
`,
	"member": `usage: cloudfield-server member role <member-id> <viewer|collaborator|admin|super_admin> [--config <file>]
       cloudfield-server member link <member-id> --github <login> [--config <file>]

role sets a member's role in the store; the last super admin is never
demoted, and a member who owns workspaces stays an admin

link prints a join link that binds the GitHub account <login> to the member
when it signs in through it (docs/teams.md#link-or-merge-sign-ins)

example:
  sudo cloudfield-server member role <member-id> super_admin
  sudo cloudfield-server member link <member-id> --github <login>
`,
	"host": `usage: cloudfield-server host join-code [--address <host:port>] [--config <file>]
       cloudfield-server host join <server host:port> [--data-dir <dir>] [--yes] [--no-service] [--bare-vms]
       cloudfield-server host serve [--data-dir <dir>]
       cloudfield-server host status [--data-dir <dir>]
       cloudfield-server host list [--config <file>]
       cloudfield-server host remove <host-id> [--config <file>]

a host is a machine that runs session VMs for a Cloudfield server, its
primary (docs/machines.md)

join-code, on the server, prints a code another machine joins with; it works
once, for 30 minutes and 5 attempts, and replaces any earlier one. --address
is the address the host dials; the default is this machine's name and the SSH
port. It refuses to run while the database is older than this binary

join, on the new machine, reads the code (input hidden, or stdin), checks
the server's key against it, joins, and installs and starts
aether-host.service; --no-service leaves running host serve to you.
--bare-vms lets the server run bare VMs on this host and is off by default.
The host must receive the server's placement key at the join, and keeps
that key for every later call

serve keeps the link; status prints it and exits 0 when connected, 3 when not

list, on the server, prints every host and its link; remove refuses a
host's key from then on and disconnects it

example:
  sudo cloudfield-server host join-code --address server.example:2222
  sudo cloudfield-server host join server.example:2222
`,
	"slack": `usage: cloudfield-server slack setup [--config <file>]
       cloudfield-server slack remove [--config <file>]

store the Slack bot's tokens, which setup asks for with input hidden or reads
from stdin, or remove them; restart the server to apply either (docs/slack.md)

example:
  sudo cloudfield-server slack setup
`,
	"vm": `usage: cloudfield-server vm install [--config <file>]

check for /dev/kvm, then install what sessions in VMs need: qemu-img,
mkfs.ext4, virtiofsd, iptables, nft and ip with apt-get when missing, Cloud
Hypervisor, and this release's guest kernel at vm-kernel
(docs/install.md#hosts-for-vm-sessions)

example:
  sudo cloudfield-server vm install
`,
	"sysbox": `usage: cloudfield-server sysbox status
       cloudfield-server sysbox install

report or install the Sysbox runtime that lets sessions start their own Docker daemon

example:
  sudo cloudfield-server sysbox install
`,
}

func exitOn(err error) {
	if err == nil {
		return
	}
	_, _ = fmt.Fprintln(os.Stderr, errorPrefix()+":", err)
	switch {
	case errors.Is(err, serverupdate.ErrRestartUnit):
		os.Exit(75)
	case errors.Is(err, errNotConnected), errors.Is(err, errHostNotLinked), errors.Is(err, errFleetNotReporting):
		os.Exit(3)
	}
	os.Exit(1)
}

// errorPrefix is the command an error line names: under any of the
// server's names, the one its usage and hints name; under any other name,
// such as a test binary or a staged file, that name.
func errorPrefix() string {
	if name := filepath.Base(os.Args[0]); !slices.Contains([]string{"aether-server", "cloudfield-server", "cfd-server"}, name) {
		return name
	}
	return selfupdate.ServerCommand()
}

var commandWord = regexp.MustCompile("(^|[\\s(`\"])cloudfield-server ")

// named is help or usage text, which names no systemd unit, with each
// command it names called by the name that runs this binary.
func named(text string) string {
	return commandWord.ReplaceAllString(text, "${1}"+selfupdate.ServerCommand()+" ")
}

func usage(w io.Writer) {
	name := selfupdate.ServerCommand()
	_, _ = fmt.Fprintf(w, "usage: %s <command>\n", name)
	var recovery string
	if os.Getenv("CLOUDFIELD_BACKUP") == "1" {
		recovery = "  backup   archive a read-only snapshot\n  restore  recover a backup into a new data directory\n"
	}
	if name == "cfd-server" {
		_, _ = fmt.Fprintln(w, "cloudfield-server and aether-server still work in place of cfd-server")
	}
	_, _ = io.WriteString(w, named(fmt.Sprintf(`
commands:
  serve    run the server
  install  write the systemd unit and the config file (same options as serve)
  remove-data-mount  remove installer storage after stopping the server
  setup    walk through the install interactively
  sysbox   status | install: let sessions start their own Docker daemon
  config   show | path | set <key> <value> | edit
  update   [--version <tag>]: replace the server and CLI binaries and restart the service
  edge     status | claim-code | trust | leave
  device   review: list members' edge devices and revoke them
  member   role <member-id> <role> | link <member-id> --github <login>: set a member's role or link a GitHub account
  host     join-code | join <address> | serve | status | list | remove: add a machine that runs session VMs (docs/machines.md)
  slack    setup | remove: store or remove the Slack bot's tokens (docs/slack.md)
  dictation install [--gpu] | status | remove: speech-to-text for the dashboard (docs/dictation.md)
  vm       install: what sessions in VMs need (session-runtime vm)
  status   memory, disk and session VMs against their limits, and what was refused for want of them
%s  version  print the version (also --version)

serve and install options, which are also the config file keys:
  %s

run "cloudfield-server serve -h" for what each one does, or keep them in %s
`, recovery, joinOptions(), serversetup.DefaultConfigPath)))
}

type serveOptions struct {
	// config is the config file as loadOptions read it, before flags.
	config               map[string]string
	dataDir              *string
	operatorFile         *string
	operatorMembership   *bool
	operatorFirstOwner   *bool
	durableCommits       *bool
	addr                 *string
	webPort              *int
	standardImage        *string
	browserImage         *string
	agentDefinitions     *string
	tailnetSignIn        *bool
	edgeURL              *edgeURLValue
	edgeReviewer         *bool
	provisioningFile     *string
	assistantSandbox     *bool
	assistantWake        *bool
	assistantAccess      *bool
	assistantCarry       *bool
	assistantActions     *bool
	awakeSettings        *bool
	conflictCoordination *bool
	assistantMemory      *bool
	assistantScreens     *bool
	carryGitWork         *bool
	lifecycleSocket      *string
	sleepAfter           *time.Duration
	agentUpdate          *bool
	gitView              *bool
	limitNotices         *bool
	sharedHelpers        *bool
	helpersPerVM         *int
	sleepWaiting         *bool
	stallThreshold       *time.Duration
	firstEventGrace      *time.Duration
	streamQuietGrace     *time.Duration
	pollInterval         *time.Duration
	runSleepAfter        *time.Duration
	vmUnloadAfter        *time.Duration
	scopedSessions       *bool
	tokenBroker          *string
	tokenBrokerCA        *string
	tokenBrokerCert      *string
	tokenBrokerKey       *string
	tokenTeamCert        *string
	tokenKeyCert         *string
	runReleaseAfter      *time.Duration
	finishedReleaseAfter *time.Duration
	helperReleaseAfter   *time.Duration
	minFreeDisk          *int64
	runCPUs              *runCPUValue
	runMemory            *runCountValue
	runPids              *runCountValue
	runDisk              *int64
	usageMetrics         *bool
	containerRuntime     *string
	sessionRuntime       *string
	vmKernel             *string
}

// serveFlags declares the server options on fs. It is the single definition
// of the option list: `serve` binds it, `install` reads the flags it was
// given off it, and `config` validates config-file keys against it, so a
// config key can never drift from a flag name. Deliberately absent is
// --config itself, which selects the file rather than living in it.
func serveFlags(fs *flag.FlagSet) *serveOptions {
	o := &serveOptions{}
	o.operatorFile = fs.String("operator-file", "", "root-owned JSON file with operator limits and compute policy")
	o.operatorFirstOwner = fs.Bool("operator-first-owner", false, "record the first owner and answer POST /v1/first-owner/acceptance on operator.sock")
	o.operatorMembership = fs.Bool("operator-membership", false, "answer POST /v1/membership on operator.sock with one account's role and revision; needs -operator-file")
	o.dataDir = fs.String("data-dir", server.DefaultDataDir, "server data directory")
	o.durableCommits = fs.Bool("durable-commits", false, "sync database commits and session history to disk before acknowledging them")
	o.addr = fs.String("addr", server.DefaultAddr, "SSH listen address")
	o.webPort = fs.Int("web-port", 0,
		"serve the dashboard over HTTPS on this host's tailnet addresses at this port (0 = off; 443 makes it https://<magicdns-name>/)")
	o.standardImage = fs.String("standard-image", server.DefaultStandardImage,
		"standard environment image: what environments and sessions start from until a member saves their own")
	browserImage := envname.Getenv("AETHER_BROWSER_IMAGE")
	if browserImage == "" {
		browserImage = server.DefaultBrowserImage
	}
	o.browserImage = fs.String("browser-image", browserImage,
		"versioned browser companion image or digest (CLOUDFIELD_BROWSER_IMAGE; never untagged or latest)")
	o.agentDefinitions = fs.String("agent-definitions", envname.Getenv("AETHER_AGENT_DEFINITIONS"),
		`JSON object of administrator-owned agent definitions (CLOUDFIELD_AGENT_DEFINITIONS)`)
	o.tailnetSignIn = fs.Bool("tailnet-sign-in", true,
		"when tailscaled runs on this host, a member who already has a tailnet login signs in by it, over SSH and on the web-port dashboard "+
			"(false = tailnet logins sign nobody in; signed-in devices connect over the tailnet either way)")
	o.edgeURL = new(edgeURLValue)
	fs.Var(o.edgeURL, "edge-url",
		"edge that signs people in with GitHub and relays SSH for them (empty = off: nobody new can join; cloudfield-server setup and install set "+edgeagent.DefaultURL+")")
	o.edgeReviewer = fs.Bool("edge-reviewer", false,
		"let a connector authorized by the edge's reviewer account, for an app directory's review, act as the member an admin binds it to "+
			"with cloudfield member link --reviewer; changed only on this host")
	o.provisioningFile = fs.String("provisioning-file", "",
		"provisioning file of a server a program made: the server takes its first owner from the signed owner statement in it, "+
			"and has no claim codes (empty = off; docs/edge.md)")
	o.assistantSandbox = fs.Bool("assistant-sandbox", false, "run every Assistant turn in its sandbox")
	o.assistantWake = fs.Bool("assistant-wake", false,
		"let each member's Assistant look at their sessions' needs while they are away and prepare picks (needs assistant-sandbox)")
	o.assistantAccess = fs.Bool("assistant-access", false,
		"let each member's assistant use the reads its guide lists under \"What it reads\" (docs/assistant.md)")
	o.assistantCarry = fs.Bool("assistant-carry-answers", false,
		"after a member's setup, let their assistant answer their own sessions' routine questions and allow or deny a tool's permission once")
	o.assistantActions = fs.Bool("assistant-actions", false,
		"let each member's assistant offer the actions its guide lists under \"What it does on a card\" (docs/assistant.md); needs -assistant-access")
	o.awakeSettings = fs.Bool("awake-settings", false,
		"let a super admin bound the sessions awake at once, in Settings → Server → Awake sessions (docs/environments.md#awake-sessions)")
	o.conflictCoordination = fs.Bool("conflict-coordination", true, "let overlapping sessions exchange coordination messages")
	o.assistantMemory = fs.Bool("assistant-memory", false,
		"let the Assistant keep memory and rules: memory tools, MEMORY.md, Settings → Memory's documents, Settings → Rules, rule and memory chips, and aether_present's rule kind (default off until release M1's proof)")
	o.assistantScreens = fs.Bool("assistant-screens", false,
		"let the Assistant recommend, order questions and offer buttons that open a place (aether_present's recommend, order and open kinds), and announce them to clients; takes effect only while -assistant-memory is on (default off)")
	o.lifecycleSocket = fs.String("lifecycle-socket", "",
		"unix socket for a supervisor on this machine: it answers whether the server is ready and whether anything uses it, "+
			"and stops the server once nothing has for -controller-sleep-after (empty = no socket, the server never stops by itself)")
	o.sleepAfter = fs.Duration("controller-sleep-after", server.DefaultSleepAfter,
		"how long nothing must have used the server before -lifecycle-socket lets it stop")
	o.carryGitWork = fs.Bool("carry-git-work", false,
		"when a sandbox is removed, copy its checkout's stashes, local tags, notes, other refs, linked worktree heads and the heads of an unfinished merge or rebase to the session's private archive, and put them back in its next sandbox, instead of keeping the checkout for them (default off)")
	o.agentUpdate = fs.Bool("agent-update", true, "update a shipped agent installed in the member home before launching it")
	o.gitView = fs.Bool("git-view", true, "run the git that stages or reads a session checkout in a view of that checkout alone")
	o.limitNotices = fs.Bool("limit-notices", false,
		"tell a session's agent when the session runs into a limit, such as a process killed for memory, and answer cloudfield-internal size")
	o.sharedHelpers = fs.Bool("shared-helpers", false,
		"run a subsession beside its session, in the session's VM, where the two may share one; a server restart interrupts a subsession that runs this way; off gives every subsession a VM of its own")
	o.helpersPerVM = fs.Int("helpers-per-vm", 4, "with shared-helpers, how many subsessions one session's VM holds beside the session, from 1 to 64")
	o.stallThreshold = fs.Duration("stall-threshold", 0,
		"how long a session may go with no output and no file changes before it parks needs-attention (0 = 10m)")
	o.firstEventGrace = fs.Duration("first-event-grace", 0,
		"how long an Enhanced turn may wait for the agent's first update before it parks as a possible stall, at most -stall-threshold (0 = 3m)")
	o.streamQuietGrace = fs.Duration("stream-quiet-grace", 0,
		"how long an Enhanced turn with no tool running may go without agent progress before it parks as a possible stall, at most -stall-threshold (0 = 5m)")
	o.pollInterval = fs.Duration("poll-interval", 0, "how often stalls are checked (0 = 30s)")
	o.runSleepAfter = fs.Duration("run-sleep-after", scheduler.DefaultRunSleepAfter,
		"how long an idle Enhanced session of an agent that can resume its conversation keeps its container running before it is stopped until its next use (0 = never); "+
			"unset, an idle session VM falls asleep after "+scheduler.DefaultVMSleepAfter.String()+" instead")
	o.vmUnloadAfter = fs.Duration("vm-unload-after", scheduler.DefaultVMUnloadAfter,
		"how long a sleeping session VM stays paused in memory, where it wakes at once, before it is saved to disk (0 = saved as it falls asleep); "+
			"the server saves it sooner when the host runs short of memory")
	o.scopedSessions = fs.Bool("scoped-sessions", false,
		"give each session VM a home of its own with only its agent's login, conversations, settings and program from the member's home, "+
			"stop it with its disks kept after -vm-unload-after instead of saving its memory to disk, and keep the member's own GitHub login out of it")
	o.tokenBroker = fs.String("repository-token-broker", "",
		"https://host[:port] of a token broker that gives each scoped session a GitHub token for its workspace's repository; needs -scoped-sessions and the five -repository-token flags")
	o.tokenBrokerCA = fs.String("repository-token-ca", "", "PEM file of the only certificate authorities trusted to sign the token broker's certificate")
	o.tokenBrokerCert = fs.String("repository-token-cert", "", "PEM file of the certificate this server presents to the token broker")
	o.tokenBrokerKey = fs.String("repository-token-key", "", "PEM file of the private key of -repository-token-cert")
	o.tokenTeamCert = fs.String("repository-token-team-certificate", "", "file of the signed team certificate sent to the token broker with each request")
	o.tokenKeyCert = fs.String("repository-token-key-certificate", "", "file of the signed key certificate sent to the token broker with each request")
	o.sleepWaiting = fs.Bool("sleep-waiting-sessions", false,
		"let a session VM that only waits fall asleep after -run-sleep-after: one whose Enhanced agent is disconnected, and an Enhanced one whose agent waits for an answer to a request, "+
			"which stays paused in memory with the request until the answer wakes it (default off)")
	o.runReleaseAfter = fs.Duration("run-release-after", scheduler.DefaultRunReleaseAfter,
		"how long an open session goes unused before its work is committed to its branch and its sandbox is removed with the files git ignores (0 = never); "+
			"the session stays open, and its next use starts a new sandbox")
	o.finishedReleaseAfter = fs.Duration("finished-release-after", 0,
		"how long after its agent reported finished, and after its last use and its last work, a sleeping session's sandbox is released as -run-release-after releases one (0 = never); "+
			"none is released until the server can prove the work in it is saved and that a new sandbox can start")
	o.helperReleaseAfter = fs.Duration("helper-release-after", 0,
		"the same for a subsession, counted from when its parent's agent read its report (0 = never); one whose report was not read waits -finished-release-after")
	o.minFreeDisk = fs.Int64("min-free-disk", 0,
		"free-byte reserve on data/runtime filesystems (0 = automatic 5-20GiB, negative = disable disk admission, the free-space check on cache promotions and the reserve VM session homes keep)")
	o.runCPUs = new(runCPUValue)
	fs.Var(o.runCPUs, "run-cpus", "CPU ceiling per session/member environment (0 = automatic, up to 8 host CPUs)")
	o.runMemory = new(runCountValue)
	fs.Var(o.runMemory, "run-memory", "memory ceiling in bytes per session/member environment (0 = automatic 8GiB)")
	o.runPids = new(runCountValue)
	fs.Var(o.runPids, "run-pids", "process ceiling per session/member environment (0 = automatic 4096)")
	o.usageMetrics = fs.Bool("usage-metrics", false, "record session usage and serve team totals on usage.sock in the data directory")
	o.runDisk = fs.Int64("run-disk", 0,
		"disk ceiling in bytes per session sandbox, saved memory left out: at it writes in a VM session fail with \"No space left on device\" until files are deleted, "+
			"and the session keeps running (0 = automatic 32GiB, negative = no limit)")
	o.containerRuntime = fs.String("container-runtime", server.DefaultContainerRuntime,
		"OCI runtime for run and member environment containers: auto uses sysbox-runc when Docker has it registered "+
			"(Docker inside sessions without --privileged), otherwise the daemon default; any other value is used as given, e.g. runc to opt out")
	o.sessionRuntime = fs.String("session-runtime", server.SessionRuntimeDocker,
		"where sessions run: docker, or vm for one Cloud Hypervisor VM per session (needs /dev/kvm, cloud-hypervisor and virtiofsd; "+
			"every other container stays on Docker)")
	o.vmKernel = fs.String("vm-kernel", server.DefaultVMKernel, "the guest kernel session VMs boot with -session-runtime vm")
	return o
}

// hostProcess and hostRoot are variables so a test starts serve on a host
// under a temporary directory.
var (
	hostProcess = serverupdate.HostProcess
	hostRoot    = "/"
)

// noPicturesEnv set to any value stops the server asking GitHub for
// members' and workspace owners' pictures.
const noPicturesEnv = "CLOUDFIELD_NO_GITHUB_PICTURES"

func pictureTransport() http.RoundTripper {
	if os.Getenv(noPicturesEnv) != "" {
		return nil
	}
	return http.DefaultTransport
}

func serve(args []string) error {
	logRing := serverlog.Install()
	host := hostProcess()
	if host.UnderSystemd() {
		lowerOOMScore()
	}
	if envname.Getenv(selfupdate.OptOutEnv) == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		if err := server.UseReleaseImageNames(ctx, selfupdate.DefaultChecker().BaseURL()); err != nil {
			slog.Warn("serve: session images keep their aether-* names", "error", err)
		}
		cancel()
	}
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	configPath := fs.String("config", serversetup.ConfigFile(),
		"options file; values here lose to flags passed on the command line")
	o := serveFlags(fs)
	serversetup.IgnoreRetired(fs)
	fs.Usage = func() {
		_, _ = fmt.Fprintf(fs.Output(), "Usage of %s:\n", fs.Name())
		fs.PrintDefaults()
		_, _ = fmt.Fprintf(fs.Output(), "Environment:\n  %s\n    \tany non-empty value turns off release checks\n"+
			"  %s\n    \tany non-empty value turns off asking GitHub for pictures\n", envname.New(selfupdate.OptOutEnv), noPicturesEnv)
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	_, from, configErr := applyConfigFile(fs, *configPath, optionalConfig(*configPath))
	if configErr != nil {
		return configErr
	}
	if *o.assistantWake && !*o.assistantSandbox {
		return errors.New("assistant-wake needs assistant-sandbox: the Assistant's own turns run only in its sandbox; set assistant-sandbox=true or assistant-wake=false")
	}
	if *o.assistantActions && !*o.assistantAccess {
		return errors.New("-assistant-actions needs -assistant-access: turn both on, or neither")
	}
	if *o.operatorFirstOwner && (*o.operatorFile == "" || *o.provisioningFile == "") {
		return errors.New("-operator-first-owner needs -operator-file and -provisioning-file")
	}
	if *o.operatorMembership && *o.operatorFile == "" {
		return errors.New("-operator-membership needs -operator-file: the lookup answers only for the operator file's team")
	}
	if *o.sharedHelpers && (*o.helpersPerVM < 1 || *o.helpersPerVM > 64) {
		return fmt.Errorf("-helpers-per-vm %d: want a number from 1 to 64", *o.helpersPerVM)
	}

	var harnesses map[string]scheduler.HarnessSpec
	if *o.agentDefinitions != "" {
		if err := json.Unmarshal([]byte(*o.agentDefinitions), &harnesses); err != nil {
			return fmt.Errorf("invalid --agent-definitions JSON: %w", err)
		}
	}
	if err := server.CheckDataDir(hostRoot, *o.dataDir, *configPath); err != nil {
		return err
	}
	if host.UnderSystemd() {
		linkSecondNames(host)
	}
	// The last update's swap record is read before the store opens: a
	// start that has to roll back must do so before this binary migrates
	// the database.
	stateDir := server.UpdateStateDir(*o.dataDir)
	trial, err := serverupdate.Boot(stateDir, host)
	if err != nil {
		return err
	}
	if !*o.gitView {
		slog.Warn("serve: staging git is not confined: git-view is false")
	} else if mountinfo, mountsErr := os.ReadFile("/proc/self/mountinfo"); mountsErr == nil {
		if warning := manyMounts(mountinfo); warning != "" {
			slog.Warn(warning)
		}
	}
	vmSleepAfter := scheduler.DefaultVMSleepAfter
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "run-sleep-after" {
			vmSleepAfter = *o.runSleepAfter
		}
	})
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, stopServe := context.WithCancelCause(ctx)
	defer stopServe(nil)
	var (
		drainMu sync.Mutex
		drained []string
	)
	drain := func(argv []string) {
		drainMu.Lock()
		drained = argv
		drainMu.Unlock()
		stopServe(errors.New("restarting for a server update"))
	}
	tokens, err := repositoryTokens(o)
	if err != nil {
		return err
	}
	policy, err := operator.Open(*o.operatorFile, *o.dataDir)
	if err != nil {
		return err
	}
	srv, err := server.New(ctx, server.Config{
		Operator:        policy,
		DataDir:         *o.dataDir,
		DurableCommits:  *o.durableCommits,
		Addr:            *o.addr,
		WebPort:         *o.webPort,
		StandardImage:   *o.standardImage,
		BrowserImage:    *o.browserImage,
		Harnesses:       harnesses,
		NoTailnetSignIn: !*o.tailnetSignIn,

		EdgeURL:          string(*o.edgeURL),
		EdgeReviewer:     *o.edgeReviewer,
		ProvisioningFile: *o.provisioningFile,
		ConfigPath:       *configPath,

		AssistantSandbox:      *o.assistantSandbox,
		AssistantWake:         *o.assistantWake,
		AssistantAccess:       *o.assistantAccess,
		AssistantCarryAnswers: *o.assistantCarry,
		AssistantActions:      *o.assistantActions,
		AwakeSettings:         *o.awakeSettings,

		CoordinationDisabled: !*o.conflictCoordination,

		AssistantMemory:  *o.assistantMemory,
		AssistantScreens: *o.assistantScreens,
		CarryGitWork:     *o.carryGitWork,

		HarnessUpdateDisabled: !*o.agentUpdate,

		GitView: *o.gitView,

		LifecycleSocket: *o.lifecycleSocket,
		SleepAfter:      *o.sleepAfter,
		Sleep:           func() { stopServe(errors.New("stopping because nothing used the server")) },

		LimitNotices: *o.limitNotices,

		SharedHelpers: *o.sharedHelpers,
		HelpersPerVM:  *o.helpersPerVM,

		// The one place a process is granted the right to replace itself
		// and to ask systemd for a restart. Nothing else supplies it, so
		// no test binary can reach the host's service manager.
		SelfUpdate:       serverupdate.Config{Host: host, Drain: drain, NewHostNames: trial.NewHostNames},
		PictureTransport: pictureTransport(),

		StallThreshold:       *o.stallThreshold,
		FirstEventGrace:      *o.firstEventGrace,
		StreamQuietGrace:     *o.streamQuietGrace,
		PollInterval:         *o.pollInterval,
		RunSleepAfter:        *o.runSleepAfter,
		VMSleepAfter:         vmSleepAfter,
		VMUnloadAfter:        *o.vmUnloadAfter,
		ScopedSessions:       *o.scopedSessions,
		RepositoryTokens:     tokens,
		SleepWaiting:         *o.sleepWaiting,
		RunReleaseAfter:      *o.runReleaseAfter,
		FinishedReleaseAfter: *o.finishedReleaseAfter,
		HelperReleaseAfter:   *o.helperReleaseAfter,
		MinFreeDiskBytes:     *o.minFreeDisk,
		RunCPULimit:          float64(*o.runCPUs),
		RunMemoryBytes:       int64(*o.runMemory),
		RunPidsLimit:         int64(*o.runPids),
		RunDiskBytes:         *o.runDisk,
		UsageMetrics:         *o.usageMetrics,
		OperatorMembership:   *o.operatorMembership,
		OperatorFirstOwner:   *o.operatorFirstOwner,

		ContainerRuntime: *o.containerRuntime,
		SessionRuntime:   *o.sessionRuntime,
		VMKernel:         *o.vmKernel,
		SysboxInstaller:  true,

		Log: logRing,
	})
	if err != nil {
		return trial.Fail(err)
	}
	// server.New has migrated the store, so the trial's deadline starts
	// now. At the deadline the process exits rather than cancelling ctx: a
	// start stuck somewhere that ignores ctx would otherwise never end.
	deadline, err := trial.Migrated()
	if err != nil {
		return trial.Fail(errors.Join(err, srv.Close()))
	}
	if !deadline.IsZero() {
		timer := time.AfterFunc(time.Until(deadline), func() {
			if expired := trial.Expire(); expired != nil {
				slog.Error("serverupdate: exiting so the next start rolls back", "error", expired)
				os.Exit(1)
			}
		})
		defer timer.Stop()
	}
	// Under its unit, before any VM starts. A data directory session VMs
	// cannot use, or files that cannot be installed, fail an update's
	// trial, which rolls back to the binary whose files are still in
	// place; on any other start the server keeps serving. The runtime
	// checks the data directory again before each new VM.
	if *o.sessionRuntime == server.SessionRuntimeVM && os.Getenv("INVOCATION_ID") != "" {
		if vmHostSupported() == nil {
			if err = serversetup.CheckReflink(*o.dataDir); err != nil && !deadline.IsZero() {
				return trial.Fail(errors.Join(err, srv.Close()))
			}
			if err != nil {
				slog.Error("session VMs: no new VM starts while the data directory fails this check", "error", err)
			}
		}
		if _, nerr := serversetup.ExcludeVMsFromNeedrestart(serversetup.NeedrestartDir); nerr != nil {
			slog.Error("session VMs: the next package upgrade may restart every running VM; `sudo "+selfupdate.ServerCommand()+" vm install` retries", "error", nerr)
		}
		vmCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err = ensureVMFiles(vmCtx, *o.vmKernel)
		cancel()
		if err != nil && !deadline.IsZero() {
			return trial.Fail(errors.Join(fmt.Errorf("install this release's files for session VMs: %w", err), srv.Close()))
		}
		if err != nil {
			slog.Error("session VMs: could not install this release's Cloud Hypervisor and guest kernel; `sudo "+selfupdate.ServerCommand()+" vm install` retries", "error", err)
		}
	}
	go commitWhenServing(ctx, srv, trial, func(bound net.Addr) {
		_, _ = fmt.Fprintf(os.Stderr, "%s %s serving SSH on %s (data dir %s)%s\n",
			selfupdate.ServerCommand(), version.String(), withBoundPort(*o.addr, bound), *o.dataDir, from)
	})
	go warnIfUnitOutdated()
	err = runWithStopBound(ctx, srv.Run, stopBound)
	drainMu.Lock()
	argv := drained
	drainMu.Unlock()
	if argv != nil {
		if errors.Is(err, errStopCut) {
			err = nil
		}
		return errors.Join(err, serverupdate.ExecAfterDrain(stateDir, host, argv))
	}
	if err != nil {
		return trial.Fail(err)
	}
	return nil
}

// stopBound is how long the server may take to stop once it is told to,
// by a signal or by its own update. It is below the unit's
// TimeoutStopSec=90, so the stacks reach the journal before systemd kills
// the process.
const stopBound = 75 * time.Second

var errStopCut = errors.New("the stop was cut short and the server exits as if killed")

// runWithStopBound runs the server and returns what run returns, or
// errStopCut when run is still stopping bound after ctx ended. It then
// leaves run where it is and writes every goroutine's stack to stderr,
// which names what the stop waited on. The next start recovers as after a
// kill.
func runWithStopBound(ctx context.Context, run func(context.Context) error, bound time.Duration) error {
	ran := make(chan error, 1)
	go func() { ran <- run(ctx) }()
	select {
	case err := <-ran:
		return err
	case <-ctx.Done():
	}
	select {
	case err := <-ran:
		return err
	case <-time.After(bound):
	}
	slog.Error("stop: not finished in time; the stacks of what it waits on follow, and the server exits as if killed", "after", bound)
	_ = pprof.Lookup("goroutine").WriteTo(os.Stderr, 1)
	return fmt.Errorf("%w after %s", errStopCut, bound)
}

// withBoundPort is the configured listen address with the port the
// listener bound, so a configured port 0 names the real one.
func withBoundPort(configured string, bound net.Addr) string {
	host, _, _ := net.SplitHostPort(configured)
	_, port, _ := net.SplitHostPort(bound.String())
	return net.JoinHostPort(host, port)
}

// commitWhenServing calls announce once the SSH listener is bound, then
// commits the start once the scheduler has recovered the runs from before
// it: the store opened and migrated in server.New, so the new binary is
// known to work.
func commitWhenServing(ctx context.Context, srv *server.Server, trial *serverupdate.Trial, announce func(net.Addr)) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for srv.SSHAddr() == nil {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
	announce(srv.SSHAddr())
	select {
	case <-ctx.Done():
		return
	case <-srv.Recovered():
	}
	if err := trial.Commit(ctx, srv.Store(), srv.Bus()); err != nil {
		slog.Error("serverupdate: record the update outcome", "error", err)
	}
}

// optionalConfig reports whether the config file at path may be missing:
// it is the file read by default, or the one the shipped unit names.
func optionalConfig(path string) bool {
	return path == serversetup.ConfigFile() || path == serversetup.DefaultConfigPath
}

// applyConfigFile loads path and applies it to fs, which must already be
// parsed: values only reach flags the operator did not pass, so an explicit
// flag always wins. optional tolerates a missing file, which is the case for
// the default path - the shipped unit names it, and an install that never
// wrote a config runs on the flag defaults. Anywhere else a missing file is
// a typo worth stopping for. It returns the values it read and the suffix
// the startup line uses to name the file that is live.
func applyConfigFile(fs *flag.FlagSet, path string, optional bool) (map[string]string, string, error) {
	if !optional {
		if _, err := os.Stat(path); err != nil {
			return nil, "", fmt.Errorf("--config: %w", err)
		}
	}
	values, err := serversetup.Load(path)
	if err != nil {
		return nil, "", err
	}
	// Apply takes a key for every flag in fs; this one is command line only.
	if _, ok := values[showServerPublicKeyFlag]; ok {
		return nil, "", fmt.Errorf("serversetup: unknown option %q", showServerPublicKeyFlag)
	}
	retired, err := serversetup.Apply(fs, values)
	if err != nil {
		return nil, "", err
	}
	// A key left over from a removed feature is worth saying out loud once
	// - the operator set it deliberately and it is no longer doing
	// anything - but it is not worth refusing to boot over.
	for _, key := range retired {
		slog.Warn("config: option no longer exists and is ignored", "option", key, "file", path)
	}
	if len(values) == 0 {
		return values, "", nil
	}
	return values, " from " + path, nil
}

// linkSecondNames gives this binary, the aether beside it and, as root,
// the unit their second names when they are missing. An update from a
// release that predates them leaves only the real files, so the first
// start of this release under systemd completes the layout. Binaries it
// may not link are left silently: a unit that runs as another user would
// repeat the warning at every start, and `aether-server update` and
// `aether update` name the command. Every process a session runs from
// this binary dispatches before serve and links nothing.
func linkSecondNames(host serverupdate.Host) {
	if self, err := os.Executable(); err == nil {
		if self, err = filepath.EvalSymlinks(self); err == nil {
			_ = selfupdate.Link(filepath.Dir(self))
		}
	}
	created, err := host.LinkUnit()
	if err != nil {
		slog.Warn("could not give the systemd unit its second name", "error", err)
	}
	// Only the start that made the link names the reload; the server never
	// reloads systemd itself, because a daemon-reload has host-wide effects.
	if created {
		go func() {
			if !serverunit.AliasResolves() {
				slog.Warn("systemd does not load " + serverunit.Name + ".service and " + serverunit.Alias +
					" as one unit yet; it does after: sudo systemctl daemon-reload")
			}
		}()
	}
}

// lowerOOMScore lowers the server's OOM score to the unit's -500, which a
// unit from before that line, left in place by updates, does not set. A
// lower score an operator set stays.
func lowerOOMScore() {
	score, err := os.ReadFile("/proc/self/oom_score_adj")
	current := 0
	if err == nil {
		current, err = strconv.Atoi(strings.TrimSpace(string(score)))
	}
	if err == nil && current > -500 {
		err = os.WriteFile("/proc/self/oom_score_adj", []byte("-500"), 0)
	}
	if err != nil {
		slog.Warn("could not set the server's OOM score; a host out of memory may kill it", "error", err)
	}
}

// warnIfUnitOutdated tells the operator when the installed systemd unit, or
// the slice beside it on a host where Docker uses that slice, is not the one
// this release ships. It only reads them: a daemon-reload has host-wide
// effects, so applying them stays the operator's call.
func warnIfUnitOutdated() {
	if os.Getenv("INVOCATION_ID") == "" {
		return
	}
	outdated, err := serversetup.UnitOutdated(serversetup.UnitPath)
	if err != nil {
		slog.Warn("could not check whether the systemd unit is up to date", "error", err)
		return
	}
	if outdated {
		slog.Warn("the installed systemd unit differs from this release's; apply it with: "+
			"sudo "+selfupdate.ServerCommand()+" install --sysbox=false && sudo systemctl daemon-reload && sudo systemctl restart "+serverunit.RestartName(),
			"unit", serversetup.UnitPath)
		return
	}
	outdated, err = serversetup.SliceOutdated(serversetup.UnitPath)
	if err != nil {
		slog.Warn("could not check whether the systemd slice is up to date", "error", err)
		return
	}
	if !outdated {
		return
	}
	docker, err := runtime.NewDocker()
	if err != nil {
		slog.Warn("could not check whether Docker places session containers in the systemd slice", "error", err)
		return
	}
	defer func() { _ = docker.Close() }()
	applies, err := docker.UsesSessionSlice(context.Background())
	if err != nil {
		slog.Warn("could not check whether Docker places session containers in the systemd slice", "error", err)
		return
	}
	if applies {
		slog.Warn("the systemd slice for session containers is missing or differs from this release's; apply it, without a restart, with: " +
			"sudo " + selfupdate.ServerCommand() + " install --sysbox=false && sudo systemctl daemon-reload")
	}
}

// manyMounts is the line serve logs when mountinfo lists more than 3,000
// mounts, or "": a staging git's view copies every mount as it starts.
func manyMounts(mountinfo []byte) string {
	n := bytes.Count(mountinfo, []byte("\n"))
	if n <= 3000 {
		return ""
	}
	return fmt.Sprintf("serve: this host has %d mounts; each staging git call copies them as it sets up its view, which takes longer with each mount", n)
}
