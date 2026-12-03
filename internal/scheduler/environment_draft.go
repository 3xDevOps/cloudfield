package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/harness"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/shellquote"
)

// draftDetectionScript only reads. Its sections start with "@@ "; the
// baseline is what images/standard/Dockerfile lists of the image itself.
const draftDetectionScript = `b=/usr/share/aether/baseline
export LC_ALL=C
echo '@@ apt-manual'
apt-mark showmanual 2>/dev/null
echo '@@ base-apt-manual'
cat "$b/apt-manual" 2>/dev/null
echo '@@ base-apt-sources'
cat "$b/apt-sources" 2>/dev/null
for f in /etc/apt/sources.list.d/*.list /etc/apt/sources.list.d/*.sources; do
	[ -f "$f" ] || continue
	echo "@@ apt-source ${f##*/}"
	cat "$f"
	echo
done
echo '@@ npm'
npm ls -g --depth=0 --parseable 2>/dev/null
echo '@@ npm-image'
env -u NPM_CONFIG_PREFIX -u npm_config_prefix npm ls -g --depth=0 --parseable 2>/dev/null
if [ -r "$b/paths" ]; then
	echo '@@ trees'
	find /usr/local /opt -mindepth 1 -maxdepth 2 2>/dev/null | sort | comm -13 "$b/paths" - | while IFS= read -r p; do
		dpkg-query -S "$p" >/dev/null 2>&1 || du -sk "$p" 2>/dev/null
	done
fi
:`

// DraftEnvironment runs the detection in member's environment terminal,
// starting it if needed, and returns a first recipe drafted from it.
func (s *Scheduler) DraftEnvironment(ctx context.Context, member domain.MemberID) (string, error) {
	code, stdout, stderr, err := s.ExecTerminal(ctx, member, draftDetectionScript)
	if err != nil {
		return "", fmt.Errorf("scheduler: draft environment: %w", err)
	}
	if code != 0 {
		return "", fmt.Errorf("scheduler: draft environment: detection exited %d: %s", code, strings.TrimSpace(stderr))
	}
	sup := s.lookupLiveTerminal(member)
	if sup == nil {
		return "", ErrTerminalNotRunning
	}
	info, err := s.cfg.Runtime.Inspect(ctx, sup.containerID)
	if err != nil {
		return "", fmt.Errorf("scheduler: draft environment: inspect the terminal: %w", err)
	}
	image, id := info.Image, info.ImageID
	if isMemberImage(member, info.Image) {
		labels, err := s.cfg.Runtime.ImageLabels(ctx, info.Image)
		if err != nil && !errors.Is(err, runtime.ErrNotFound) {
			return "", fmt.Errorf("scheduler: draft environment: %w", err)
		}
		image, id = labels[standardImageLabel], labels[standardImageIDLabel]
	}
	if image != "" && id != "" {
		image += " (" + id + ")"
	}
	return draftRecipe(stdout, image, s.cfg.Now()), nil
}

type aptSource struct {
	name, key string
	lines     []string
}

type detection struct {
	sections map[string][]string
	sources  []aptSource
}

func parseDetection(out string) detection {
	d := detection{sections: map[string][]string{}}
	section := ""
	for line := range strings.Lines(out) {
		line = strings.TrimRight(line, "\r\n")
		if name, ok := strings.CutPrefix(line, "@@ apt-source "); ok {
			section = "apt-source"
			d.sources = append(d.sources, aptSource{name: name})
			continue
		}
		if name, ok := strings.CutPrefix(line, "@@ "); ok {
			section = name
			d.sections[section] = nil
			continue
		}
		if section == "apt-source" {
			d.sources[len(d.sources)-1].lines = append(d.sources[len(d.sources)-1].lines, line)
		} else if line != "" {
			d.sections[section] = append(d.sections[section], line)
		}
	}
	return d
}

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

// draftRecipe writes the recipe for detected, the output of
// draftDetectionScript. Without the standard image's baseline it lists no
// packages and no trees: against the wrong base both are mostly wrong.
func draftRecipe(detected, standardImage string, now time.Time) string {
	d := parseDetection(detected)
	_, treesKnown := d.sections["trees"]
	base := len(d.sections["base-apt-manual"]) > 0
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("#!/bin/sh")
	line("set -e")
	from := "an unknown standard image (this environment's saved image predates Cloudfield recording it)"
	if standardImage != "" {
		from = "the standard image " + standardImage
	}
	line("# Drafted by Cloudfield on %s from %s.", now.UTC().Format("2006-01-02 15:04 UTC"), from)
	line("# It holds only what Cloudfield detected: anything installed another way is missing.")

	var sources []aptSource
	for _, src := range d.sources {
		src.lines, src.key = aptSourceLines(src)
		if len(src.lines) > 0 && (!base || !slices.Contains(d.sections["base-apt-sources"], src.name)) {
			sources = append(sources, src)
		}
	}
	if len(sources) > 0 {
		line("")
		if base {
			line("# apt sources the standard image does not have.")
		} else {
			line("# apt sources found here. The standard image lists none of its own, so its sources may be among them; re-add only yours.")
		}
	}
	for _, src := range sources {
		file := "/etc/apt/sources.list.d/" + src.name
		line("# %s", file)
		for _, l := range src.lines {
			line("#   %s", l)
		}
		line("# TODO: fetch the signing key %s with the vendor's documented command.", cmp.Or(src.key, "this source needs"))
		if base {
			quoted := make([]string, len(src.lines))
			for i, l := range src.lines {
				quoted[i] = shellquote.QuoteAlways(l)
			}
			line("printf '%%s\\n' %s | sudo tee %s >/dev/null", strings.Join(quoted, " "), shellquote.Quote(file))
		}
	}

	line("")
	if !base {
		line("# apt packages: unknown. The standard image this environment started from lists no packages of its own, so yours cannot be told from its. `grep Commandline: /var/log/apt/history.log` shows the apt commands run here.")
	} else if packages := missing(d.sections["apt-manual"], d.sections["base-apt-manual"]); len(packages) > 0 {
		line("sudo apt-get update")
		line("sudo apt-get install -y %s", quoteAll(packages))
	} else if len(sources) > 0 {
		line("sudo apt-get update")
	}

	skip := slices.Concat(bundledNPM, managedNPM())
	home := missing(npmNames(d.sections["npm"]), skip)
	if len(home) > 0 {
		line("npm install -g %s", quoteAll(home))
	}
	if image := missing(npmNames(d.sections["npm-image"]), slices.Concat(skip, home)); len(image) > 0 {
		line("sudo npm install -g %s", quoteAll(image))
	}

	line("")
	if !treesKnown {
		line("# Files under /usr/local and /opt that no apt package owns: not determined, because the standard image this environment started from lists none of its own.")
	} else if trees := unexplainedTrees(d.sections["trees"]); len(trees) > 0 {
		line("# Under /usr/local and /opt, owned by no apt package and not in the standard image. No command here reinstalls them; add the installer you used.")
		for _, t := range trees {
			line("#   %s", t)
		}
	}
	return b.String()
}

var signedBy = regexp.MustCompile(`(?i)signed-by[=:]\s*(/\S+?)(?:\]|\s|$)`)

// aptSourceLines keeps a .list file's deb lines and a .sources file's
// fields, never a key written inline, and names the key file they use.
func aptSourceLines(src aptSource) (kept []string, key string) {
	deb822 := strings.HasSuffix(src.name, ".sources")
	for _, l := range src.lines {
		fields := strings.Fields(l)
		switch {
		case len(fields) == 0:
			if deb822 && len(kept) > 0 && kept[len(kept)-1] != "" {
				kept = append(kept, "")
			}
			continue
		case deb822 && (l[0] == ' ' || l[0] == '\t' || !strings.HasSuffix(fields[0], ":")):
			continue
		case deb822 && strings.EqualFold(fields[0], "signed-by:") && (len(fields) < 2 || !strings.HasPrefix(fields[1], "/")):
			continue
		case !deb822 && fields[0] != "deb" && fields[0] != "deb-src":
			continue
		}
		kept = append(kept, l)
		if m := signedBy.FindStringSubmatch(l); m != nil {
			key = m[1]
		}
	}
	if len(kept) > 0 && kept[len(kept)-1] == "" {
		kept = kept[:len(kept)-1]
	}
	return kept, key
}

func npmNames(lines []string) []string {
	var out []string
	for _, l := range lines {
		if i := strings.LastIndex(l, "/node_modules/"); i >= 0 {
			out = append(out, l[i+len("/node_modules/"):])
		}
	}
	return out
}

// unexplainedTrees reads `du -sk` lines and keeps the shallowest path of
// each tree, leaving out the paths Cloudfield itself provides.
func unexplainedTrees(lines []string) []string {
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
		trees = append(trees, tree{path.Clean(p), kib})
	}
	slices.SortFunc(trees, func(a, b tree) int { return strings.Compare(a.path, b.path) })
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
