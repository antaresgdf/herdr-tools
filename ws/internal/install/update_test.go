package install

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
)

// thereRunner runs the update's commands with sh on this computer, in home
// (the machine's), with its own Herdr home there.
func thereRunner(t *testing.T, home string) Runner {
	return func(ctx context.Context, _ string, stdin io.Reader, argv ...string) (string, error) {
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Env = append(os.Environ(), "HOME="+home, "XDG_DATA_HOME=", "HERDR_APP_HOME=")
		cmd.Stdin = stdin
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		if err := cmd.Run(); err != nil {
			return out.String(), fmt.Errorf("%v: %w: %s", argv, err, errb.String())
		}
		return out.String(), nil
	}
}

// hcHere answers hc --version and hc machine ls like hc here; machine update
// is recorded, and each later machine ls takes the next of states.
type hcHere struct {
	version string
	states  []string // "connected 0.1.22", one per machine ls
	calls   []string
}

func (h *hcHere) run(_ context.Context, program string, args ...string) (string, int, error) {
	call := strings.Join(append([]string{program}, args...), " ")
	h.calls = append(h.calls, call)
	switch call {
	case "hc --version":
		return "hc " + h.version + "\n", 0, nil
	case "hc machine update vps":
		return "updated vps\n", 0, nil
	case "hc machine ls --json":
		state := h.states[0]
		if len(h.states) > 1 {
			h.states = h.states[1:]
		}
		s, v, _ := strings.Cut(state, " ")
		return fmt.Sprintf(`{"machines":[{"name":"other","state":"connected","version":"9.9.9"},{"name":"vps","state":%q,"version":%q}]}`, s, v), 0, nil
	}
	return "", 1, fmt.Errorf("unexpected %s", call)
}

// testPlatform is this computer's, as the facts script there (here) reports it.
func testPlatform(t *testing.T) (string, string) {
	out, err := exec.Command("uname", "-sm").Output()
	if err != nil {
		t.Fatal(err)
	}
	goos, goarch, err := platform(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	return goos, goarch
}

// herdrHome makes a Herdr home with herdr-tools' mods of release version, each
// with a file of text, a file Herdr writes and a test; and the layout.
func herdrHome(t *testing.T, dir, version, text string) {
	t.Helper()
	for _, m := range HerdrMods {
		write(t, filepath.Join(dir, "mods", m, "main.js"), "// "+m+" "+text+"\n", 0o644)
		write(t, filepath.Join(dir, "mods", m, "release.js"), `export const RELEASE = Object.freeze({
  "version": "`+version+`",
});
`, 0o644)
		write(t, filepath.Join(dir, "mods", m, "jsconfig.json"), "{}", 0o644)
		write(t, filepath.Join(dir, "mods", m, "gpui-kit.d.ts"), "//", 0o644)
		write(t, filepath.Join(dir, "mods", m, "main.test.js"), "//", 0o644)
	}
	write(t, filepath.Join(dir, "layouts", HerdrLayout), `{"layout":"`+text+`"}`, 0o644)
}

// updater installs release 1.0.0 here with an archive for this computer's
// platform in its SHA256SUMS, and gives an Updater for machine "vps" in there.
func updater(t *testing.T, there string, hc *hcHere) (Updater, string) {
	t.Helper()
	p := testPaths(t)
	goos, goarch := testPlatform(t)
	rel := release(t, "1.0.0", false)
	const want = "4ac5e0f4d39e1e4c8d8f0b2b7ef2f2c3b4a5d6e7f8091a2b3c4d5e6f708192a3"
	write(t, filepath.Join(rel, SumsFile), want+"  "+ArchiveName("1.0.0", goos, goarch)+"\n", 0o644)
	if err := Install(context.Background(), opts(p, rel)); err != nil {
		t.Fatal(err)
	}
	here := filepath.Join(t.TempDir(), "herdr-app")
	herdrHome(t, here, "1.0.0", "new")
	return Updater{
		Machine: "vps", Paths: p, State: State{Version: "1.0.0", Source: t.TempDir()},
		Run: thereRunner(t, there), Here: hc.run, HerdrHome: here,
		Pause: func(time.Duration) {}, Out: io.Discard,
	}, want
}

func part(t *testing.T, r Report, name string) Part {
	t.Helper()
	for _, p := range r.Parts {
		if p.Part == name {
			return p
		}
	}
	t.Fatalf("no part %s in %+v", name, r.Parts)
	return Part{}
}

func TestCheckComparesEveryPartWithThisComputer(t *testing.T) {
	there := t.TempDir()
	hc := &hcHere{version: "0.1.23", states: []string{"connected 0.1.22"}}
	u, want := updater(t, there, hc)
	ctx := context.Background()
	r, err := u.Check(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p := part(t, r, PartCore); p.State != StateBehind || !p.Update || p.Here != "0.1.23" || p.There != "0.1.22" {
		t.Fatalf("core: %+v", p)
	}
	if p := part(t, r, PartTools); p.State != StateBehind || !p.Update || p.Detail != "not installed there" {
		t.Fatalf("tools: %+v", p)
	}
	if p := part(t, r, PartMods); p.State != StateAbsent || p.Update {
		t.Fatalf("mods without Herdr there: %+v", p)
	}
	// Until herdr-tools there is the one here, nothing there can be asked of the agents.
	if p := part(t, r, PartAgents); p.State != StateBlocked || p.Update {
		t.Fatalf("agents: %+v", p)
	}

	// The release here is there, from the same archive; hc there is newer.
	data := filepath.Join(there, ".local", "share", "herdr-tools")
	for _, c := range strings.Fields(releaseCLIs) {
		write(t, filepath.Join(data, "versions", "1.0.0", "bin", c), "#!/bin/sh\n", 0o755)
	}
	write(t, filepath.Join(data, "versions", "1.0.0", ArchiveFile), want+"\n", 0o644)
	write(t, filepath.Join(data, "current", "release.json"), `{"version": "1.0.0"}`, 0o644)
	write(t, filepath.Join(there, ".config", "herdr-app", "mods", "agents", "main.js"), "shipped", 0o644)
	hc.states = []string{"connected 0.1.30"}
	u.Run = func(ctx context.Context, m string, stdin io.Reader, argv ...string) (string, error) {
		if slices.Contains(argv, "-agents") {
			return `[{"key":"claude","name":"Claude Code","installed":true,"version":"2.1","running":false,"updatable":true},{"key":"pi","name":"Pi","installed":false}]` + "\n", nil
		}
		return thereRunner(t, there)(ctx, m, stdin, argv...)
	}
	r, err = u.Check(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p := part(t, r, PartCore); p.State != StateNewer || p.Update {
		t.Fatalf("an hc newer there stays: %+v", p)
	}
	if p := part(t, r, PartTools); p.State != StateCurrent || p.Update {
		t.Fatalf("tools: %+v", p)
	}
	if p := part(t, r, PartMods); p.State != StateAbsent || !strings.Contains(p.Detail, "herdr-ws layout") {
		t.Fatalf("Herdr there without the layout: %+v", p)
	}
	if p := part(t, r, "claude"); p.State != StateCurrent || p.There != "2.1" {
		t.Fatalf("claude: %+v", p)
	}
	if slices.ContainsFunc(r.Parts, func(p Part) bool { return p.Part == "pi" || p.Part == PartAgents }) {
		t.Fatalf("an agent not installed there has no part: %+v", r.Parts)
	}

	// A rebuilt release of the same version differs.
	write(t, filepath.Join(data, "versions", "1.0.0", ArchiveFile), "an older build\n", 0o644)
	if p := part(t, mustCheck(t, u), PartTools); p.State != StateDiffers || !p.Update {
		t.Fatalf("tools rebuilt: %+v", p)
	}
}

func mustCheck(t *testing.T, u Updater) Report {
	t.Helper()
	r, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCheckRefusesAMachineThatIsNotConnected(t *testing.T) {
	u, _ := updater(t, t.TempDir(), &hcHere{version: "0.1.23", states: []string{"needs_login 0.1.22"}})
	if _, err := u.Check(context.Background()); err == nil || err.Error() != "vps is needs login: connect it first" {
		t.Fatalf("%v", err)
	}
	u.Machine = "gone"
	if _, err := u.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "not a machine of hc machine ls") {
		t.Fatalf("%v", err)
	}
}

func TestToolsWithoutAnArchiveForTheMachineSayWhatBuildsIt(t *testing.T) {
	u, _ := updater(t, t.TempDir(), &hcHere{version: "0.1.23", states: []string{"connected 0.1.23"}})
	p := u.toolsPart(machineFacts{OS: "linux", Arch: "riscv", Herdr: "none"})
	if p.State != StateBlocked || p.Update || !strings.Contains(p.Detail, "make install builds it") {
		t.Fatalf("%+v", p)
	}
}

func TestModsStepReplacesTheModsThereAfterABackup(t *testing.T) {
	there := t.TempDir()
	u, _ := updater(t, there, &hcHere{version: "0.1.23", states: []string{"connected 0.1.23"}})
	var out bytes.Buffer
	u.Out = &out
	herdrThere := filepath.Join(there, ".config", "herdr-app")
	herdrHome(t, herdrThere, "0.9.0", "old")
	write(t, filepath.Join(herdrThere, "mods", "ws-git", "gone.js"), "a file the new mod has not", 0o644)
	write(t, filepath.Join(herdrThere, "mods", "agents", "main.js"), "a shipped mod", 0o644)
	ctx := context.Background()

	f, err := u.facts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p := u.modsPart(f); p.State != StateBehind || !p.Update || p.There != "0.9.0" || p.Here != "1.0.0" ||
		p.Detail != fmt.Sprintf("%d differ: %s, layout", len(HerdrMods)+1, strings.Join(HerdrMods, ", ")) {
		t.Fatalf("mods: %+v", p)
	}
	if err := u.Step(ctx, PartMods); err != nil {
		t.Fatal(err)
	}
	for _, m := range HerdrMods {
		if got := read(t, filepath.Join(herdrThere, "mods", m, "main.js")); got != "// "+m+" new\n" {
			t.Fatalf("%s: %q", m, got)
		}
		// Herdr there writes its own; tests are not sent.
		for _, name := range []string{"jsconfig.json", "gpui-kit.d.ts", "main.test.js"} {
			if _, err := os.Stat(filepath.Join(herdrThere, "mods", m, name)); err == nil {
				t.Fatalf("%s/%s was sent", m, name)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(herdrThere, "mods", "ws-git", "gone.js")); err == nil {
		t.Fatal("a mod is replaced whole")
	}
	if read(t, filepath.Join(herdrThere, "mods", "agents", "main.js")) != "a shipped mod" {
		t.Fatal("other mods stay")
	}
	if read(t, filepath.Join(herdrThere, "layouts", HerdrLayout)) != `{"layout":"new"}` {
		t.Fatal("the layout is sent")
	}
	if left, _ := filepath.Glob(filepath.Join(herdrThere, ".herdr-tools-*")); len(left) > 0 {
		t.Fatalf("the update removes its folder: %v", left)
	}
	backups, _ := filepath.Glob(filepath.Join(there, ".local", "share", "herdr-tools", "backups", "mods-*.tar.gz"))
	if len(backups) != 1 {
		t.Fatalf("backups: %v", backups)
	}
	listing, err := exec.Command("tar", "-tzf", backups[0]).Output()
	if err != nil || !strings.Contains(string(listing), "mods/ws-git/gone.js") || !strings.Contains(string(listing), "layouts/"+HerdrLayout) {
		t.Fatalf("the backup holds the mods before: %s %v", listing, err)
	}
	if !strings.Contains(out.String(), "the ones before are in") {
		t.Fatalf("output: %q", out.String())
	}
	if f, _ = u.facts(ctx); u.modsPart(f).State != StateCurrent {
		t.Fatalf("after the update: %+v", u.modsPart(f))
	}
	if err := u.Step(ctx, PartMods); err == nil || !strings.Contains(err.Error(), "nothing to update") {
		t.Fatalf("mods that match: %v", err)
	}

	// Edited there under the same version: they differ, and come back. Three backups stay.
	for i := range 4 {
		write(t, filepath.Join(herdrThere, "mods", "code", "main.js"), fmt.Sprintf("edited %d", i), 0o644)
		f, _ = u.facts(ctx)
		if p := u.modsPart(f); p.State != StateDiffers || p.Detail != "1 differ: code" {
			t.Fatalf("edited: %+v", p)
		}
		if err := u.Step(ctx, PartMods); err != nil {
			t.Fatal(err)
		}
	}
	if backups, _ = filepath.Glob(filepath.Join(there, ".local", "share", "herdr-tools", "backups", "mods-*.tar.gz")); len(backups) != 3 {
		t.Fatalf("the last three backups stay: %v", backups)
	}

	// Newer there: another computer updated them, and they stay.
	herdrHome(t, herdrThere, "1.1.0", "newer")
	f, _ = u.facts(ctx)
	if p := u.modsPart(f); p.State != StateNewer || p.Update {
		t.Fatalf("newer: %+v", p)
	}
	if err := u.Step(ctx, PartMods); err == nil || read(t, filepath.Join(herdrThere, "mods", "code", "main.js")) != "// code newer\n" {
		t.Fatalf("newer mods are not replaced: %v", err)
	}
}

func TestCoreStepWaitsForTheMachineToComeBackWithThisHC(t *testing.T) {
	hc := &hcHere{version: "0.1.23", states: []string{"connected 0.1.22", "connected 0.1.22", "connecting 0.1.22", "connected 0.1.23"}}
	u, _ := updater(t, t.TempDir(), hc)
	var out bytes.Buffer
	u.Out = &out
	if err := u.Step(context.Background(), PartCore); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(hc.calls, "hc machine update vps") || !strings.Contains(out.String(), "Herdr core on vps is 0.1.23") {
		t.Fatalf("calls %v, output %q", hc.calls, out.String())
	}
	if err := u.Step(context.Background(), PartCore); err == nil || !strings.Contains(err.Error(), "nothing to update") {
		t.Fatalf("a current core: %v", err)
	}

	hc = &hcHere{version: "0.1.23", states: []string{"connected 0.1.22"}}
	u.Here = hc.run
	if err := u.Step(context.Background(), PartCore); err == nil || !strings.Contains(err.Error(), "did not come back with hc 0.1.23") {
		t.Fatalf("a machine that stays behind: %v", err)
	}
}

func TestAnAgentNeedsAnUpdateWhenItLacksFlagsAndDoesNotRun(t *testing.T) {
	got := agentPartsOf("vps", []agent.Fact{
		{Key: "claude", Name: "Claude Code", Installed: true, Version: "2.1", Updatable: true},
		{Key: "codex", Name: "Codex", Installed: true, Version: "0.143.0", Missing: []string{"--no-daemon"}, Updatable: true},
		{Key: "pi", Name: "Pi", Installed: true, Error: "pi --help: exit status 1"},
	})
	want := []Part{
		{Part: "claude", Name: "Claude Code", There: "2.1", State: StateCurrent},
		{Part: "codex", Name: "Codex", There: "0.143.0", State: StateBehind, Update: true, Detail: "its help lacks --no-daemon"},
		{Part: "pi", Name: "Pi", State: StateBlocked, Detail: "pi --help: exit status 1: update it on vps yourself"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v", got)
	}
	running := agentPartsOf("vps", []agent.Fact{{Key: "codex", Name: "Codex", Installed: true, Missing: []string{"--no-daemon"}, Updatable: true, Running: true}})
	if running[0].Update || running[0].State != StateBlocked || !strings.Contains(running[0].Detail, "runs there now") {
		t.Fatalf("a running agent: %+v", running)
	}
}

func TestStepRunsTheAgentsUpdateThereWithTheReleaseInUseHere(t *testing.T) {
	u, _ := updater(t, t.TempDir(), &hcHere{version: "0.1.23", states: []string{"connected 0.1.23"}})
	var argv []string
	u.Run = func(_ context.Context, _ string, _ io.Reader, a ...string) (string, error) {
		argv = a
		return "codex updated\n", nil
	}
	var out bytes.Buffer
	u.Out = &out
	if err := u.Step(context.Background(), "codex"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(argv[3:], " ") != "versions/1.0.0 vps update -agent codex" || out.String() != "codex updated\n" {
		t.Fatalf("argv %q, output %q", argv, out.String())
	}
	if err := u.Step(context.Background(), "gemini"); err == nil {
		t.Fatal("an unknown part is refused")
	}
}

// HerdrMods are the folders of mods/ in the repository.
func TestHerdrModsAreTheRepositorysMods(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join("..", "..", "..", "mods"))
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	if !slices.Equal(dirs, HerdrMods) {
		t.Fatalf("mods/ has %v, HerdrMods %v", dirs, HerdrMods)
	}
	if _, err := os.Stat(filepath.Join("..", "..", "..", "layouts", HerdrLayout)); err != nil {
		t.Fatal(err)
	}
}
