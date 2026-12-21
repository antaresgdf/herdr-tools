package install

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/agent"
)

// herdr-tools update brings another machine up to this computer, part by
// part: Herdr core (hc), the herdr-tools release in use here, the mods and
// the layout of Herdr there (from this computer's Herdr), and the agents,
// with their own update commands. This computer is the measure: nothing is
// asked of the internet, and nothing newer there is replaced by older.

// The parts of a machine, in the order an update takes them.
const (
	PartCore   = "core"
	PartTools  = "tools"
	PartMods   = "mods"
	PartAgents = "agents" // the agents' row while herdr-tools there cannot be asked; else one part per agent, by its key
)

// The states of a part.
const (
	StateCurrent = "current" // as here
	StateBehind  = "behind"  // older there, or missing
	StateDiffers = "differs" // the same version, other files (a development build)
	StateNewer   = "newer"   // newer there: left as it is
	StateAbsent  = "absent"  // nothing to update there (no Herdr home, another layout)
	StateBlocked = "blocked" // cannot be updated now; Detail says why
)

// HerdrMods are herdr-tools' mods, the folders of mods/ in the repository;
// HerdrLayout its layout. An update sends them from this computer's Herdr.
var HerdrMods = []string{"code", "herdr-agents", "herdr-bots", "new-menu-ws", "sheet-side-ws", "sheet-tabs-ws", "ws-git"}

const HerdrLayout = "herdr-ws.json"

// modsArchiveName is the archive of the mods an update sends.
const modsArchiveName = "herdr-mods.tar.gz"

// coreTries and corePause: how long an update waits for hc there to come
// back after hc machine update restarted it (two minutes).
const (
	coreTries = 60
	corePause = 2 * time.Second
)

// skippedModFile: what Herdr writes into a mod's folder itself, and tests.
// make herdr leaves the same out.
func skippedModFile(name string) bool {
	return name == "jsconfig.json" || strings.HasSuffix(name, ".d.ts") || strings.HasSuffix(name, ".test.js")
}

// HerdrHome is Herdr's home folder: HERDR_APP_HOME when set, as for Herdr itself.
func HerdrHome(home string) string {
	if h := os.Getenv("HERDR_APP_HOME"); h != "" {
		return h
	}
	return filepath.Join(home, ".config", "herdr-app")
}

// Part is one part of a machine and how it compares with this computer.
type Part struct {
	Part   string `json:"part"` // PartCore, PartTools, PartMods, PartAgents or an agent's key
	Name   string `json:"name"`
	Here   string `json:"here,omitempty"`
	There  string `json:"there,omitempty"`
	State  string `json:"state"`
	Update bool   `json:"update"` // update -step can bring it up to this computer
	Detail string `json:"detail,omitempty"`
}

// Report is update -check: the machine's parts, in the order an update takes them.
type Report struct {
	Machine string `json:"machine"`
	Parts   []Part `json:"parts"`
}

// Updater compares a machine with this computer and updates its parts.
type Updater struct {
	Machine   string
	Paths     Paths
	State     State  // the release in use here
	Run       Runner // commands there
	Here      Cmd    // hc here
	HerdrHome string // this computer's Herdr home: the mods sent come from it
	Pause     func(time.Duration)
	Out       io.Writer
}

// Check compares every part of the machine with this computer.
func (u Updater) Check(ctx context.Context) (Report, error) {
	if u.State.Version == "" {
		return Report{}, errors.New("install herdr-tools here first")
	}
	core, err := u.corePart(ctx)
	if err != nil {
		return Report{}, err
	}
	f, err := u.facts(ctx)
	if err != nil {
		return Report{}, err
	}
	tools := u.toolsPart(f)
	parts := []Part{core, tools, u.modsPart(f)}
	agents, err := u.agentParts(ctx, tools)
	if err != nil {
		return Report{}, err
	}
	return Report{Machine: u.Machine, Parts: append(parts, agents...)}, nil
}

// Step brings one part up to this computer: core, tools, mods or an agent's
// key. One update runs on a machine at a time.
func (u Updater) Step(ctx context.Context, part string) error {
	unlock, err := lockFile(filepath.Join(filepath.Dir(u.Paths.Data), ".herdr-tools-update-"+lockName(u.Machine)+".lock"))
	if err != nil {
		return err
	}
	defer unlock()
	if _, ok := agent.Lookup(part); ok {
		// herdr-tools there refuses an agent that runs, or one with no update command.
		out, err := u.Run(ctx, u.Machine, nil, "sh", "-c", releaseCLI, "versions/"+u.State.Version, u.Machine, "update", "-agent", part)
		_, _ = fmt.Fprint(u.Out, out)
		return err
	}
	var p Part
	switch part {
	case PartCore:
		if p, err = u.corePart(ctx); err != nil {
			return err
		}
	case PartTools, PartMods:
		f, err := u.facts(ctx)
		if err != nil {
			return err
		}
		p = u.toolsPart(f)
		if part == PartMods {
			p = u.modsPart(f)
		}
	default:
		return fmt.Errorf("no part %q: core, tools, mods or an agent (claude, codex)", part)
	}
	if !p.Update {
		return fmt.Errorf("%s on %s: nothing to update (%s)", p.Name, u.Machine, cmp.Or(p.Detail, p.State))
	}
	switch part {
	case PartCore:
		return u.updateCore(ctx)
	case PartTools:
		return InstallOn(ctx, u.Run, u.Machine, u.Paths, u.State, u.Out)
	default:
		return u.sendMods(ctx)
	}
}

// --- Herdr core ---

type coreMachine struct{ Name, State, Version string }

func (u Updater) hc(ctx context.Context, args ...string) (string, error) {
	out, code, err := u.Here(ctx, "hc", args...)
	if err == nil && code != 0 {
		err = fmt.Errorf("hc %s: exit status %d: %s", strings.Join(args, " "), code, strings.TrimSpace(out))
	}
	return out, err
}

func (u Updater) machine(ctx context.Context) (coreMachine, error) {
	out, err := u.hc(ctx, "machine", "ls", "--json")
	if err != nil {
		return coreMachine{}, err
	}
	var list struct{ Machines []coreMachine }
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return coreMachine{}, fmt.Errorf("hc machine ls: %w", err)
	}
	for _, m := range list.Machines {
		if m.Name == u.Machine {
			return m, nil
		}
	}
	return coreMachine{}, fmt.Errorf("%s is not a machine of hc machine ls", u.Machine)
}

// hcVersion is this computer's hc: "hc 0.1.23" gives 0.1.23.
func (u Updater) hcVersion(ctx context.Context) (string, error) {
	out, err := u.hc(ctx, "--version")
	if err != nil {
		return "", err
	}
	f := strings.Fields(out)
	if len(f) != 2 {
		return "", fmt.Errorf("hc --version printed %q", out)
	}
	return f[1], nil
}

func (u Updater) corePart(ctx context.Context) (Part, error) {
	here, err := u.hcVersion(ctx)
	if err != nil {
		return Part{}, err
	}
	m, err := u.machine(ctx)
	if err != nil {
		return Part{}, err
	}
	if m.State != "connected" {
		return Part{}, fmt.Errorf("%s is %s: connect it first", u.Machine, strings.ReplaceAll(cmp.Or(m.State, "not connected"), "_", " "))
	}
	p := Part{Part: PartCore, Name: "Herdr core", Here: here, There: m.Version}
	c, err := compareVersions(m.Version, here)
	switch {
	case err != nil:
		p.State, p.Detail = StateBlocked, err.Error()
	case c < 0:
		p.State, p.Update = StateBehind, true
	case c > 0:
		p.State, p.Detail = StateNewer, "newer there than here: hc update brings this computer up to it"
	default:
		p.State = StateCurrent
	}
	return p, nil
}

// updateCore copies this computer's hc there (hc machine update), which
// restarts hc there, and waits until the machine is back with it.
func (u Updater) updateCore(ctx context.Context) error {
	here, err := u.hcVersion(ctx)
	if err != nil {
		return err
	}
	out, err := u.hc(ctx, "machine", "update", u.Machine)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprint(u.Out, out)
	var m coreMachine
	for range coreTries {
		if m, err = u.machine(ctx); err == nil && m.State == "connected" && m.Version == here {
			_, _ = fmt.Fprintf(u.Out, "Herdr core on %s is %s\n", u.Machine, here)
			return nil
		}
		u.Pause(corePause)
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("%s did not come back with hc %s within %s: it is %s, hc %s", u.Machine, here, coreTries*corePause, m.State, m.Version)
}

// --- what the machine has ---

// machineFacts is what factsScript found there.
type machineFacts struct {
	OS, Arch    string
	Current     string // the release in use there
	ReleaseCLIs bool   // the release in use here is there, with all its CLIs
	ArchiveSHA  string // ... from the archive with this SHA-256
	Herdr       string // "none": no Herdr home; "nolayout": no herdr-ws layout; "ok"
	ModsVersion string // the release the mods there name
	Sums        map[string]string
}

// factsScript prints what an update compares, one fact per line: $0 is the
// release in use here, the arguments are HerdrMods.
const factsScript = `v=$0
H="${HERDR_APP_HOME:-$HOME/.config/herdr-app}"
data="${XDG_DATA_HOME:-$HOME/.local/share}/herdr-tools"
echo "uname $(uname -sm)"
echo "current $(sed -n 's/.*"version": *"\([^"]*\)".*/\1/p' "$data/current/release.json" 2>/dev/null | head -n 1)"
d="$data/versions/$v" clis=yes
for c in ` + releaseCLIs + `; do [ -x "$d/bin/$c" ] || clis=no; done
echo "release $clis $(cat "$d/` + ArchiveFile + `" 2>/dev/null)"
if [ ! -d "$H" ]; then echo "herdr none"; exit 0; fi
if [ ! -f "$H/layouts/` + HerdrLayout + `" ]; then echo "herdr nolayout"; exit 0; fi
echo "herdr ok"
echo "mods $(sed -n 's/.*"version": *"\([^"]*\)".*/\1/p' "$H/mods/ws-git/release.js" 2>/dev/null | head -n 1)"
if command -v sha256sum >/dev/null 2>&1; then sum=sha256sum; else sum="shasum -a 256"; fi
cd "$H"
{ for m; do [ ! -d "mods/$m" ] || find "mods/$m" -type f ! -name jsconfig.json ! -name '*.d.ts' ! -name '*.test.js'; done; echo "layouts/` + HerdrLayout + `"; } |
  while IFS= read -r f; do echo "sum $($sum "$f")"; done`

func (u Updater) facts(ctx context.Context) (machineFacts, error) {
	out, err := u.Run(ctx, u.Machine, nil, append([]string{"sh", "-c", factsScript, u.State.Version}, HerdrMods...)...)
	if err != nil {
		return machineFacts{}, err
	}
	return parseFacts(out)
}

func parseFacts(out string) (machineFacts, error) {
	f := machineFacts{Sums: map[string]string{}}
	for line := range strings.Lines(out) {
		key, rest, _ := strings.Cut(strings.TrimRight(line, "\n"), " ")
		switch key {
		case "uname":
			goos, goarch, err := platform(rest)
			if err != nil {
				return f, err
			}
			f.OS, f.Arch = goos, goarch
		case "current":
			f.Current = strings.TrimSpace(rest)
		case "release":
			clis, sha, _ := strings.Cut(rest, " ")
			f.ReleaseCLIs, f.ArchiveSHA = clis == "yes", strings.TrimSpace(sha)
		case "herdr":
			f.Herdr = rest
		case "mods":
			f.ModsVersion = strings.TrimSpace(rest)
		case "sum":
			sha, path, ok := strings.Cut(rest, "  ")
			if ok {
				f.Sums[path] = sha
			}
		}
	}
	if f.OS == "" || f.Herdr == "" {
		return f, fmt.Errorf("the machine's facts are incomplete: %q", out)
	}
	return f, nil
}

// --- herdr-tools ---

func (u Updater) toolsPart(f machineFacts) Part {
	v := u.State.Version
	p := Part{Part: PartTools, Name: "herdr-tools", Here: v, There: f.Current}
	name := ArchiveName(v, f.OS, f.Arch)
	sums, err := os.ReadFile(filepath.Join(u.Paths.Current(), SumsFile))
	if err != nil {
		p.State, p.Detail = StateBlocked, err.Error()
		return p
	}
	want, ok := parseSums(sums)[name]
	switch {
	case !ok:
		p.State, p.Detail = StateBlocked, fmt.Sprintf("herdr-tools %s here has no archive for %s/%s: make install builds it for the machines of hc machine ls", v, f.OS, f.Arch)
		return p
	case f.ReleaseCLIs && f.ArchiveSHA == want:
		p.State, p.There = StateCurrent, v
		return p
	}
	p.Update = true
	if f.Current == "" {
		p.State, p.Detail = StateBehind, "not installed there"
		return p
	}
	switch c, err := compareVersions(f.Current, v); {
	case err != nil:
		p.State, p.Detail = StateBehind, err.Error()
	case c == 0:
		p.State, p.Detail = StateDiffers, "another build of the same version"
	case c > 0:
		p.State, p.Detail = StateBehind, fmt.Sprintf("%s is in use there; %s goes in beside it for the mods of this computer", f.Current, v)
	default:
		p.State = StateBehind
	}
	return p
}

// --- the mods of Herdr there ---

var releaseVersion = regexp.MustCompile(`"version":\s*"([^"]+)"`)

// localMods are the files of HerdrMods and HerdrLayout in this computer's
// Herdr home, path -> SHA-256, and the release the mods name.
func localMods(home string) (map[string]string, string, error) {
	sums := map[string]string{}
	for _, m := range HerdrMods {
		dir := filepath.Join(home, "mods", m)
		if _, err := os.Stat(dir); err != nil {
			return nil, "", fmt.Errorf("this computer's Herdr has no mod %s: %w", m, err)
		}
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || skippedModFile(d.Name()) {
				return err
			}
			sha, err := fileSHA256(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(home, path)
			sums[filepath.ToSlash(rel)] = sha
			return err
		})
		if err != nil {
			return nil, "", err
		}
	}
	layout := filepath.Join(home, "layouts", HerdrLayout)
	sha, err := fileSHA256(layout)
	if err != nil {
		return nil, "", fmt.Errorf("this computer's Herdr has no layout %s: %w", HerdrLayout, err)
	}
	sums["layouts/"+HerdrLayout] = sha
	raw, err := os.ReadFile(filepath.Join(home, "mods", "ws-git", "release.js"))
	if err != nil {
		return nil, "", err
	}
	match := releaseVersion.FindSubmatch(raw)
	if match == nil {
		return nil, "", errors.New("mods/ws-git/release.js names no version")
	}
	return sums, string(match[1]), nil
}

// differingMods names the mods (and "layout") whose files differ between here and there.
func differingMods(here, there map[string]string) []string {
	unit := func(path string) string {
		if rest, ok := strings.CutPrefix(path, "mods/"); ok {
			name, _, _ := strings.Cut(rest, "/")
			return name
		}
		return "layout"
	}
	differ := map[string]bool{}
	for path, sha := range here {
		if there[path] != sha {
			differ[unit(path)] = true
		}
	}
	for path := range there {
		if _, ok := here[path]; !ok {
			differ[unit(path)] = true
		}
	}
	var out []string
	for _, name := range append(slices.Clone(HerdrMods), "layout") {
		if differ[name] {
			out = append(out, name)
		}
	}
	return out
}

func (u Updater) modsPart(f machineFacts) Part {
	p := Part{Part: PartMods, Name: "Herdr mods", There: f.ModsVersion}
	switch f.Herdr {
	case "none":
		p.State, p.Detail = StateAbsent, "Herdr has no home folder there"
		return p
	case "nolayout":
		p.State, p.Detail = StateAbsent, "Herdr there has no herdr-ws layout"
		return p
	}
	here, version, err := localMods(u.HerdrHome)
	if err != nil {
		p.State, p.Detail = StateBlocked, err.Error()
		return p
	}
	p.Here = version
	if f.ModsVersion != "" {
		if c, err := compareVersions(f.ModsVersion, version); err == nil && c > 0 {
			p.State, p.Detail = StateNewer, "newer there than here"
			return p
		}
	}
	differ := differingMods(here, f.Sums)
	if len(differ) == 0 {
		p.State = StateCurrent
		return p
	}
	p.Update = true
	p.State = StateBehind
	if f.ModsVersion == version {
		p.State = StateDiffers
	}
	p.Detail = fmt.Sprintf("%d differ: %s", len(differ), strings.Join(differ, ", "))
	return p
}

// modsArchive packs HerdrMods and HerdrLayout from this computer's Herdr home,
// without the files skippedModFile names.
func modsArchive(home string) ([]byte, error) {
	sums, _, err := localMods(home)
	if err != nil {
		return nil, err
	}
	paths := slices.Sorted(func(yield func(string) bool) {
		for p := range sums {
			if !yield(p) {
				return
			}
		}
	})
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	dirs := map[string]bool{}
	for _, rel := range paths {
		for dir := filepath.ToSlash(filepath.Dir(rel)); dir != "." && !dirs[dir]; dir = filepath.ToSlash(filepath.Dir(dir)) {
			dirs[dir] = true
		}
	}
	for _, dir := range slices.Sorted(func(yield func(string) bool) {
		for d := range dirs {
			if !yield(d) {
				return
			}
		}
	}) {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: dir + "/", Mode: 0o755}); err != nil {
			return nil, err
		}
	}
	for _, rel := range paths {
		path := filepath.Join(home, filepath.FromSlash(rel))
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: rel, Mode: int64(info.Mode().Perm()), Size: int64(len(data))}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// modsScript puts the mods of archive $1 in folder $0 into the Herdr home
// there, mod by mod, and the layout: the ones there before go to a backup
// first (the last three stay). Herdr there loads the new ones by itself.
// The arguments are HerdrMods.
const modsScript = `set -e
d=$0 a=$1
shift
H="${HERDR_APP_HOME:-$HOME/.config/herdr-app}"
[ -f "$H/layouts/` + HerdrLayout + `" ] || { echo "Herdr on this machine has no herdr-ws layout" >&2; exit 1; }
x=$(mktemp -d "$H/.herdr-tools-XXXXXX")
trap 'rm -rf "$x" "$d"' EXIT
tar -xzf "$d/$a" -C "$x"
for m; do [ -d "$x/mods/$m" ] || { echo "the archive lacks mods/$m" >&2; exit 1; }; done
[ -f "$x/layouts/` + HerdrLayout + `" ] || { echo "the archive lacks layouts/` + HerdrLayout + `" >&2; exit 1; }
b="${XDG_DATA_HOME:-$HOME/.local/share}/herdr-tools/backups"
mkdir -p "$b"
keep=layouts/` + HerdrLayout + `
for m; do [ ! -d "$H/mods/$m" ] || keep="$keep mods/$m"; done
backup="$b/mods-$(date +%Y%m%d-%H%M%S)-$$.tar.gz"
(cd "$H" && tar -czf "$backup" $keep)
ls -1t "$b"/mods-*.tar.gz 2>/dev/null | tail -n +4 | while IFS= read -r f; do rm -f "$f"; done
mkdir "$x/old"
for m; do
  [ ! -d "$H/mods/$m" ] || mv "$H/mods/$m" "$x/old/$m"
  mv "$x/mods/$m" "$H/mods/$m"
done
mv "$x/layouts/` + HerdrLayout + `" "$H/layouts/` + HerdrLayout + `"
echo "the mods and the layout are in $H; the ones before are in $backup"`

func (u Updater) sendMods(ctx context.Context) error {
	archive, err := modsArchive(u.HerdrHome)
	if err != nil {
		return err
	}
	dir, remove, err := uploadDir(ctx, u.Run, u.Machine)
	if err != nil {
		return err
	}
	// The script removes the folder when it ends; this when it never started.
	defer remove()
	if err := sendFile(ctx, u.Run, u.Machine, bytes.NewReader(archive), dir, modsArchiveName); err != nil {
		return err
	}
	out, err := u.Run(ctx, u.Machine, nil, append([]string{"sh", "-c", modsScript, dir, modsArchiveName}, HerdrMods...)...)
	_, _ = fmt.Fprint(u.Out, out)
	return err
}

// --- the agents ---

// agentParts asks herdr-tools there, of the release in use here, for the
// agents: only once that release is there.
func (u Updater) agentParts(ctx context.Context, tools Part) ([]Part, error) {
	if tools.State != StateCurrent {
		return []Part{{Part: PartAgents, Name: "Agents", State: StateBlocked, Detail: "checked once herdr-tools there is the one of this computer"}}, nil
	}
	out, err := u.Run(ctx, u.Machine, nil, "sh", "-c", releaseCLI, "versions/"+u.State.Version, u.Machine, "update", "-agents")
	if err != nil {
		return nil, err
	}
	var facts []agent.Fact
	if err := json.Unmarshal([]byte(out), &facts); err != nil {
		return nil, fmt.Errorf("update -agents on %s: %w", u.Machine, err)
	}
	return agentPartsOf(u.Machine, facts), nil
}

// agentPartsOf turns the agents found on machine into parts: one that lacks
// flags herdr-tools uses, or whose help cannot be read, needs an update.
func agentPartsOf(machine string, facts []agent.Fact) []Part {
	var out []Part
	for _, f := range facts {
		if !f.Installed {
			continue
		}
		p := Part{Part: f.Key, Name: f.Name, There: f.Version, State: StateCurrent}
		why := f.Error
		if len(f.Missing) > 0 {
			why = "its help lacks " + strings.Join(f.Missing, ", ")
		}
		switch {
		case why == "":
		case !f.Updatable:
			p.State, p.Detail = StateBlocked, why+": update it on "+machine+" yourself"
		case f.Running:
			p.State, p.Detail = StateBlocked, why+"; it runs there now: update it once it stops"
		default:
			p.State, p.Update, p.Detail = StateBehind, true, why
		}
		out = append(out, p)
	}
	return out
}
