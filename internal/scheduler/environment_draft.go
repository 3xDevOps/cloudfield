package scheduler

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/harness"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/shellquote"
)

// draftDetectionScript only reads, and never the content of an apt source,
// which can hold a token. $1 frames each section, so no output can end one;
// the baseline is what images/standard/Dockerfile lists of the image itself.
const draftDetectionScript = `m=$1
a=/etc/apt
b=/usr/share/cloudfield/baseline
export LC_ALL=C
section() {
	name=$1
	shift
	echo "$m begin $name"
	"$@"
	printf '\n%s end %s %s\n' "$m" "$name" "$?"
}
sources() ( cd "$a" && { [ ! -e sources.list ] || sha256sum sources.list; } && find sources.list.d -maxdepth 1 -type f -exec sha256sum {} + )
npm_dir() { [ ! -e "$1" ] || find "$1" -mindepth 1 -maxdepth 2 ! -name '.*' \( -type d -o -type l \) -printf '%y %P\n'; }
image_npm() { node=$(command -v node) && node=$(readlink -f "$node") && npm_dir "$(dirname "$(dirname "$node")")/lib/node_modules"; }
trees() {
	found=$(find /usr/local /opt -mindepth 1 -maxdepth 2) || [ -n "$found" ] || return
	printf '%s\n' "$found" | sort | comm -13 "$b/paths" - | while IFS= read -r p; do
		dpkg-query -S "$p" >/dev/null 2>&1 || du -sk "$p" || [ -e "$p" ] || exit
	done
}
section apt-manual apt-mark showmanual
section base-apt-manual cat "$b/apt-manual"
section base-apt-sources cat "$b/apt-sources"
section apt-sources sources
section npm npm_dir "${NPM_CONFIG_PREFIX:-${npm_config_prefix:-$HOME/.local}}/lib/node_modules"
section npm-image image_npm
if [ -r "$b/paths" ]; then section trees trees; fi`

// draftSections name what each section reads, for a draft that says it
// could not read one.
var draftSections = map[string]string{
	"apt-manual":       "apt packages",
	"base-apt-manual":  "",
	"base-apt-sources": "",
	"apt-sources":      "apt sources",
	"npm":              "npm packages in your npm prefix",
	"npm-image":        "npm packages in the image's Node",
	"trees":            "paths under /usr/local and /opt",
}

// DraftEnvironment runs the detection in member's environment terminal,
// starting it if needed, and returns a first recipe drafted from it.
func (s *Scheduler) DraftEnvironment(ctx context.Context, member domain.MemberID) (string, error) {
	if _, err := s.EnsureTerminal(ctx, member); err != nil {
		return "", fmt.Errorf("scheduler: draft environment: %w", err)
	}
	return s.DraftRunningEnvironment(ctx, member, s.cfg.Now())
}

// DraftRunningEnvironment drafts a recipe, as of at, from member's
// environment terminal while it runs, and starts nothing. A plain sh with a
// fixed PATH runs the detection, so the member's shell start-up files do
// not.
func (s *Scheduler) DraftRunningEnvironment(ctx context.Context, member domain.MemberID, at time.Time) (string, error) {
	sup := s.lookupLiveTerminal(member)
	if sup == nil {
		return "", ErrTerminalNotRunning
	}
	info, err := s.cfg.Runtime.Inspect(ctx, sup.containerID)
	if err != nil {
		return "", fmt.Errorf("scheduler: draft environment: inspect the terminal: %w", err)
	}
	marker := rand.Text()
	execCtx, cancel := context.WithTimeout(ctx, protocol.TerminalExecTimeout)
	defer cancel()
	argv := []string{"/usr/bin/env", "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "/bin/sh", "-c", draftDetectionScript, "sh", marker}
	code, stdout, stderr, err := s.cfg.Runtime.Exec(execCtx, sup.containerID, argv, sup.home)
	if err != nil {
		return "", fmt.Errorf("scheduler: draft environment: %w", err)
	}
	if code != 0 {
		return "", fmt.Errorf("scheduler: draft environment: detection exited %d: %q", code, strings.TrimSpace(stderr))
	}
	d, err := parseDetection(stdout, marker)
	if err != nil {
		return "", fmt.Errorf("scheduler: draft environment: %w", err)
	}
	from := "an unknown standard image (this environment's saved image predates Cloudfield recording it)"
	image, id := info.Image, info.ImageID
	if isMemberImage(member, info.Image) {
		labels, labelErr := s.cfg.Runtime.ImageLabels(ctx, info.Image)
		if labelErr != nil && !errors.Is(labelErr, runtime.ErrNotFound) {
			return "", fmt.Errorf("scheduler: draft environment: %w", labelErr)
		}
		image, id = labels[standardImageLabel], labels[standardImageIDLabel]
	}
	if image != "" {
		from = "the standard image " + image
		if id != "" {
			from += " (" + id + ")"
		}
	}
	m, err := s.cfg.Store.GetMember(ctx, member)
	if err != nil {
		return "", fmt.Errorf("scheduler: draft environment: %w", err)
	}
	notice := ""
	if cause := s.unstartableCause(m.Image); cause != "" && info.Image != m.Image {
		notice = fmt.Sprintf("Your saved image %s cannot start (%s), so this environment runs %s, and this draft describes that one.", m.Image, cause, info.Image)
	}
	return draftRecipe(d, from, notice, at), nil
}

type detection struct {
	// sections holds the output of each section that succeeded; failed
	// names those that did not.
	sections map[string][]string
	failed   []string
}

// parseDetection refuses output whose framing is not the script's: the
// member's environment produces it.
func parseDetection(out, marker string) (detection, error) {
	d := detection{sections: map[string][]string{}}
	open := ""
	var lines []string
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\r\n")
		frame, ok := strings.CutPrefix(line, marker+" ")
		if !ok {
			switch {
			case open != "" && line != "":
				lines = append(lines, line)
			case open == "" && line != "":
				return detection{}, fmt.Errorf("detection printed outside a section: %q", line)
			}
			continue
		}
		f := strings.Fields(frame)
		switch {
		case len(f) == 2 && f[0] == "begin" && open == "":
			_, known := draftSections[f[1]]
			_, seen := d.sections[f[1]]
			if !known || seen || slices.Contains(d.failed, f[1]) {
				return detection{}, fmt.Errorf("detection section %q is unknown or repeated", f[1])
			}
			open, lines = f[1], nil
		case len(f) == 3 && f[0] == "end" && f[1] == open:
			if f[2] == "0" {
				d.sections[open] = lines
			} else {
				d.failed = append(d.failed, open)
			}
			open = ""
		default:
			return detection{}, fmt.Errorf("detection framing out of order: %q", frame)
		}
	}
	if open != "" {
		return detection{}, fmt.Errorf("detection section %q did not end", open)
	}
	return d, nil
}

var (
	// Debian policy 5.6.1, with the architecture apt-mark adds.
	debianPackage = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]+(:[a-z0-9-]+)?$`)
	npmPackage    = regexp.MustCompile(`^(@[a-z0-9~][a-z0-9._~-]*/)?[a-z0-9~][a-z0-9._~-]*$`)
	sourceName    = regexp.MustCompile(`^sources\.list(\.d/[A-Za-z0-9_][A-Za-z0-9_.-]*\.(list|sources))?$`)
)

// bundledNPM come with Node itself.
var bundledNPM = []string{"npm", "corepack"}

func managedNPM() []string {
	var out []string
	for _, p := range harness.Profiles() {
		out = append(out, p.NPMPackage)
		if p.ACPInstall != nil {
			out = append(out, p.ACPInstall.Package, p.ACPInstall.CLIPackage)
		}
	}
	return out
}

// draftRecipe writes the recipe for d. Without the standard image's
// baseline it lists no packages and no trees: against the wrong base both
// are mostly wrong. It never writes an apt source's content.
func draftRecipe(d detection, from, notice string, now time.Time) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	unexpected := func(name string) { line("# not listed, unexpected name: %q", name) }
	line("#!/bin/sh")
	line("set -e")
	line("# Drafted by Cloudfield on %s from %s.", now.UTC().Format("2006-01-02 15:04 UTC"), from)
	if notice != "" {
		line("# %s", notice)
	}
	line("# It holds only what Cloudfield detected: anything installed another way is missing.")
	for _, name := range d.failed {
		if what := draftSections[name]; what != "" {
			line("# Could not read the %s; none are listed.", what)
		}
	}
	base := len(d.sections["base-apt-manual"]) > 0

	line("")
	if sums, ok := d.sections["apt-sources"]; ok {
		baseSums, current := sourceSums(d.sections["base-apt-sources"], nil), sourceSums(sums, unexpected)
		for _, file := range slices.Sorted(maps.Keys(current)) {
			switch baseSum, inBase := baseSums[file]; {
			case !base:
				line("# TODO: /etc/apt/%s: the standard image lists no sources to compare with. If you added a source there, add it by hand before the install line.", file)
			case !inBase:
				line("# TODO: add the apt source in /etc/apt/%s by hand before the install line; Cloudfield does not copy a source.", file)
			case baseSum != current[file]:
				line("# TODO: /etc/apt/%s differs from the standard image's; add the sources you put in it by hand before the install line.", file)
			}
		}
	}
	if !base {
		line("# apt packages: unknown. The standard image this environment started from lists no packages of its own, so yours cannot be told from its. `grep Commandline: /var/log/apt/history.log` shows the apt commands run here.")
	} else if manual, ok := d.sections["apt-manual"]; ok {
		if packages := valid(missing(manual, d.sections["base-apt-manual"]), debianPackage, unexpected); len(packages) > 0 {
			line("sudo apt-get update")
			line("sudo apt-get install -y %s", quoteAll(packages))
		}
	}

	skip := slices.Concat(bundledNPM, managedNPM())
	home := npmPackages(d.sections["npm"], skip, unexpected, line)
	if len(home) > 0 {
		line("npm install -g %s", quoteAll(home))
	}
	if image := npmPackages(d.sections["npm-image"], slices.Concat(skip, home), unexpected, line); len(image) > 0 {
		line("sudo npm install -g %s", quoteAll(image))
	}

	line("")
	_, treesRead := d.sections["trees"]
	switch {
	case !base:
		line("# Files under /usr/local and /opt that no apt package owns: not determined, because the standard image this environment started from lists none of its own.")
	case treesRead:
		if trees := unexplainedTrees(d.sections["trees"], unexpected); len(trees) > 0 {
			line("# Under /usr/local and /opt, owned by no apt package and not in the standard image. No command here reinstalls them; add the installer you used.")
			for _, t := range trees {
				line("#   %s", t)
			}
		}
	}
	return b.String()
}

// sourceSums reads `sha256sum` lines of files under /etc/apt that apt
// reads, by path relative to it; other names go to unexpected, if given.
func sourceSums(lines []string, unexpected func(string)) map[string]string {
	out := map[string]string{}
	for _, l := range lines {
		sum, file, _ := strings.Cut(l, "  ")
		switch {
		case sourceName.MatchString(file):
			out[file] = sum
		case unexpected != nil && strings.HasPrefix(file, "sources.list.d/") && (strings.HasSuffix(file, ".list") || strings.HasSuffix(file, ".sources")):
			unexpected(file)
		}
	}
	return out
}

// npmPackages reads `find -printf '%y %P'` lines of a node_modules
// directory: its packages, a linked one as a line to install by hand.
func npmPackages(lines, skip []string, unexpected func(string), line func(string, ...any)) []string {
	var names []string
	for _, l := range lines {
		kind, name, _ := strings.Cut(l, " ")
		scope, _, scoped := strings.Cut(name, "/")
		if scoped != strings.HasPrefix(scope, "@") || strings.Count(name, "/") > 1 || slices.Contains(skip, name) {
			continue
		}
		if kind == "l" && npmPackage.MatchString(name) {
			line("# TODO: %s is linked into the npm prefix (npm link); install it by hand.", name)
			continue
		}
		names = append(names, name)
	}
	return valid(missing(names, nil), npmPackage, unexpected)
}

func valid(names []string, grammar *regexp.Regexp, unexpected func(string)) []string {
	var out []string
	for _, name := range names {
		if grammar.MatchString(name) {
			out = append(out, name)
		} else {
			unexpected(name)
		}
	}
	return out
}

// unexplainedTrees reads `du -sk` lines and keeps the shallowest path of
// each tree, leaving out the paths Cloudfield itself provides. A path a
// terminal would not print as it reads goes to unexpected.
func unexplainedTrees(lines []string, unexpected func(string)) []string {
	type tree struct {
		path string
		kib  int64
	}
	var trees []tree
	for _, l := range lines {
		size, p, ok := strings.Cut(l, "\t")
		kib, err := strconv.ParseInt(size, 10, 64)
		if !ok || err != nil || !path.IsAbs(p) {
			continue
		}
		if !utf8.ValidString(p) || strings.ContainsFunc(p, func(r rune) bool { return !unicode.IsPrint(r) }) {
			unexpected(p)
			continue
		}
		trees = append(trees, tree{path.Clean(p), kib})
	}
	slices.SortFunc(trees, func(a, b tree) int { return cmp.Compare(a.path, b.path) })
	var out, kept []string
	for _, t := range trees {
		if slices.ContainsFunc(slices.Concat(kept, runtime.ReservedPaths), func(parent string) bool {
			return t.path == parent || strings.HasPrefix(t.path, parent+"/")
		}) {
			continue
		}
		kept = append(kept, t.path)
		out = append(out, t.path+" ("+formatKiB(t.kib)+")")
	}
	return out
}

func formatKiB(kib int64) string {
	switch {
	case kib < 1024:
		return strconv.FormatInt(kib, 10) + " KiB"
	case kib < 1024*1024:
		return strconv.FormatFloat(float64(kib)/1024, 'f', 1, 64) + " MiB"
	}
	return strconv.FormatFloat(float64(kib)/(1024*1024), 'f', 1, 64) + " GiB"
}

// missing returns the sorted names of have that are not in base.
func missing(have, base []string) []string {
	var out []string
	for _, name := range have {
		if !slices.Contains(base, name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func quoteAll(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = shellquote.Quote(name)
	}
	return strings.Join(quoted, " ")
}
