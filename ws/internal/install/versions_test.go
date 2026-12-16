package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"0.9.0", "0.10.0", -1},
		{"1.2.3", "1.2.2", 1},
		{"1.0.0-rc1", "1.0.0", -1},
		{"1.0.0", "1.0.0-rc1", 1},
		{"1.0.0-rc1", "1.0.0-rc2", -1},
		{"1.0.0-rc9", "1.0.0-rc10", -1},
		{"1.0.0-1", "1.0.0-rc", -1},
		{"1.0.0-rc.1", "1.0.0-rc.1.1", -1},
	} {
		got, err := compareVersions(c.a, c.b)
		if err != nil || got != c.want {
			t.Errorf("%s vs %s: %d %v, want %d", c.a, c.b, got, err, c.want)
		}
	}
	for _, bad := range []string{"1.0", "v1.0.0", "1.x.0", ""} {
		if _, err := compareVersions(bad, "1.0.0"); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
}

func versionNames(t *testing.T, p Paths) string {
	t.Helper()
	entries, err := os.ReadDir(p.versions())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, ",")
}

func TestKeepNewerPutsAnOlderReleaseBesideTheOneInUse(t *testing.T) {
	p := testPaths(t)
	ctx := context.Background()
	if err := Install(ctx, opts(p, release(t, "2.0.0", false))); err != nil {
		t.Fatal(err)
	}
	stopped := false
	o := opts(p, release(t, "1.0.0", false))
	o.KeepNewer = true
	o.StopDaemon = func(context.Context) error { stopped = true; return nil }
	var out bytes.Buffer
	o.Out = &out
	if err := Install(ctx, o); err != nil {
		t.Fatal(err)
	}
	if st, _ := ReadState(p); st.Version != "2.0.0" {
		t.Fatalf("the newer release must stay in use: %+v", st)
	}
	if got := read(t, filepath.Join(p.BinDir, "ws")); !strings.Contains(got, "ws 2.0.0") {
		t.Fatalf("the links must stay on the newer release: %q", got)
	}
	if got := read(t, filepath.Join(p.version("1.0.0"), "bin", "ws")); !strings.Contains(got, "ws 1.0.0") {
		t.Fatalf("the older release goes beside it: %q", got)
	}
	if stopped {
		t.Fatal("the daemon of the release in use keeps running")
	}
	if !usedSince(p.version("1.0.0"), time.Now().Add(-time.Minute)) {
		t.Fatal("a release put beside counts as used")
	}
	if !strings.Contains(out.String(), "stays in use") {
		t.Fatalf("output: %q", out.String())
	}
	// A newer release with KeepNewer takes over as usual.
	o = opts(p, release(t, "3.0.0", false))
	o.KeepNewer = true
	if err := Install(ctx, o); err != nil {
		t.Fatal(err)
	}
	if st, _ := ReadState(p); st.Version != "3.0.0" || st.Previous != "2.0.0" {
		t.Fatalf("state: %+v", st)
	}
	if got := versionNames(t, p); got != "1.0.0,2.0.0,3.0.0" {
		t.Fatalf("1.0.0 was used just now and stays: %s", got)
	}
}

func TestPruningKeepsReleasesUsedRecentlyAndDropsTheRest(t *testing.T) {
	p := testPaths(t)
	ctx := context.Background()
	for _, v := range []string{"1.0.0", "1.1.0"} {
		o := opts(p, release(t, v, false))
		o.KeepNewer = true
		if err := Install(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	// 1.1.0 becomes the previous release; 1.0.0 is neither, but its install for another computer marked it used.
	if err := Install(ctx, opts(p, release(t, "1.2.0", false))); err != nil {
		t.Fatal(err)
	}
	if got := versionNames(t, p); got != "1.0.0,1.1.0,1.2.0" {
		t.Fatalf("1.0.0 was marked used less than %s ago: %s", KeepUnused, got)
	}
	old := time.Now().Add(-KeepUnused - time.Hour)
	for _, v := range []string{"1.0.0", "1.1.0"} {
		if err := os.Chtimes(filepath.Join(p.version(v), UsedFile), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := Install(ctx, opts(p, release(t, "1.3.0", false))); err != nil {
		t.Fatal(err)
	}
	if got := versionNames(t, p); got != "1.2.0,1.3.0" {
		t.Fatalf("releases no mod checked for %s go: %s", KeepUnused, got)
	}
}

func TestInstallChangesNothingWhenTheLinksCannotGoIn(t *testing.T) {
	p := testPaths(t)
	ctx := context.Background()
	if err := Install(ctx, opts(p, release(t, "1.0.0", false))); err != nil {
		t.Fatal(err)
	}
	// The bin folder became a file: the links cannot go in.
	if err := os.RemoveAll(p.BinDir); err != nil {
		t.Fatal(err)
	}
	write(t, p.BinDir, "not a folder", 0o644)
	err := Install(ctx, opts(p, release(t, "2.0.0", false)))
	if err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("want a refusal before any change: %v", err)
	}
	if st, _ := ReadState(p); st.Version != "1.0.0" {
		t.Fatalf("state: %+v", st)
	}
	if target, _ := os.Readlink(p.Current()); target != filepath.Join("versions", "1.0.0") {
		t.Fatalf("current: %s", target)
	}
}

func TestRemoveVersionRemovesOneReleaseNotInUse(t *testing.T) {
	p := testPaths(t)
	ctx := context.Background()
	for _, v := range []string{"1.0.0", "1.1.0"} {
		if err := Install(ctx, opts(p, release(t, v, false))); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveVersion(p, "1.1.0", io.Discard); err == nil {
		t.Fatal("the release in use must not be removed alone")
	}
	if err := RemoveVersion(p, "9.9.9", io.Discard); err == nil {
		t.Fatal("a release that is not there is an error")
	}
	if err := RemoveVersion(p, "../x", io.Discard); err == nil {
		t.Fatal("a path is not a version")
	}
	if err := RemoveVersion(p, "1.0.0", io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := versionNames(t, p); got != "1.1.0" {
		t.Fatalf("versions: %s", got)
	}
	if st, _ := ReadState(p); st.Previous != "" || st.Version != "1.1.0" {
		t.Fatalf("state: %+v", st)
	}
}

func TestRemoveVersionKeepsTheReleaseInUseWhateverNamesIt(t *testing.T) {
	ctx := context.Background()
	// An install cut short between current and the state: both count.
	p := testPaths(t)
	for _, v := range []string{"1.0.0", "2.0.0"} {
		if err := Install(ctx, opts(p, release(t, v, false))); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeState(p, State{Version: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"1.0.0", "2.0.0"} {
		if err := RemoveVersion(p, v, io.Discard); err == nil || !strings.Contains(err.Error(), "is in use") {
			t.Fatalf("%s: %v", v, err)
		}
	}
	if got := versionNames(t, p); got != "1.0.0,2.0.0" {
		t.Fatalf("versions: %s", got)
	}
	// A file system that ignores case finds the same folder by another name.
	p = testPaths(t)
	for _, v := range []string{"2.0.0-RC1", "3.0.0-RC1"} {
		if err := Install(ctx, opts(p, release(t, v, false))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(p.version("3.0.0-rc1")); err != nil {
		t.Skip("this file system tells case apart")
	}
	if err := RemoveVersion(p, "3.0.0-rc1", io.Discard); err == nil || !strings.Contains(err.Error(), "is in use") {
		t.Fatalf("%v", err)
	}
	if err := RemoveVersion(p, "2.0.0-rc1", io.Discard); err != nil {
		t.Fatal(err)
	}
	if st, _ := ReadState(p); st.Previous != "" || st.Version != "3.0.0-RC1" {
		t.Fatalf("state: %+v", st)
	}
}

func TestAnUploadFolderTakesAwayOnlyOldUploads(t *testing.T) {
	home := t.TempDir()
	cache := filepath.Join(home, ".cache")
	old := time.Now().Add(-48 * time.Hour)
	mine := []string{filepath.Join(cache, "herdr-tools-installer-notes.txt"), filepath.Join(cache, "herdr-tools-install-backup", "x")}
	killed, running := filepath.Join(cache, "herdr-tools", "uploads", "abc123"), filepath.Join(cache, "herdr-tools", "uploads", "def456")
	for _, f := range append([]string{filepath.Join(killed, "part"), filepath.Join(running, "part")}, mine...) {
		write(t, f, "x", 0o644)
	}
	for _, f := range append([]string{killed, filepath.Dir(mine[1])}, mine...) {
		if err := os.Chtimes(f, old, old); err != nil {
			t.Fatal(err)
		}
	}
	out, err := shellRunner(t, home)(context.Background(), "", nil, "sh", "-c", newUploadDir)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(strings.TrimSpace(out)); err != nil || !info.IsDir() || filepath.Dir(strings.TrimSpace(out)) != filepath.Dir(killed) {
		t.Fatalf("%q %v", out, err)
	}
	if _, err := os.Stat(killed); !os.IsNotExist(err) {
		t.Fatal("a killed install's folder goes")
	}
	for _, f := range append([]string{running}, mine...) {
		if _, err := os.Stat(f); err != nil {
			t.Fatalf("%s must stay: %v", f, err)
		}
	}
}

// machineFake answers InstallOn's steps like a Linux machine: has says
// whether it has the release already; fail fails the chunk with that index.
type machineFake struct {
	has     bool
	fail    int
	chunks  []int
	removed []string
	targets []string // where the chunks went: "dir/name"
	install []string
	sums    string // what installUpload got on stdin
	dirs    int
}

func (m *machineFake) run(_ context.Context, _ string, stdin io.Reader, argv ...string) (string, error) {
	switch {
	case argv[0] == "uname":
		return "Linux x86_64\n", nil
	case argv[0] == "rm":
		m.removed = append(m.removed, argv[len(argv)-1])
		return "", nil
	case len(argv) > 2 && argv[2] == hasRelease:
		if m.has {
			return "yes\n", nil
		}
		return "no\n", nil
	case len(argv) > 2 && argv[2] == newUploadDir:
		m.dirs++
		return fmt.Sprintf("/home/me/.cache/herdr-tools/uploads/%d\n", m.dirs), nil
	case stdin != nil && argv[2] != installUpload:
		b, _ := io.ReadAll(stdin)
		if len(m.chunks) == m.fail {
			return "", fmt.Errorf("connection lost")
		}
		m.chunks = append(m.chunks, len(b))
		if len(argv) == 5 && argv[2] == `cat >> "$0/$1"` {
			m.targets = append(m.targets, argv[3]+"/"+argv[4])
		}
		return "", nil
	case len(argv) > 2 && argv[2] == installUpload:
		m.install = argv[3:]
		b, _ := io.ReadAll(stdin)
		m.sums = string(b)
		return "installed\n", nil
	}
	return "", fmt.Errorf("unexpected %v", argv)
}

// installedHere installs release 1.0.0 here from a dist folder that has its Linux archive.
func installedHere(t *testing.T) (Paths, State, string, string) {
	t.Helper()
	p := testPaths(t)
	dist := t.TempDir()
	name := ArchiveName("1.0.0", "linux", "amd64")
	write(t, filepath.Join(dist, name), strings.Repeat("x", chunk+10), 0o644)
	sum, _ := fileSHA256(filepath.Join(dist, name))
	rel := release(t, "1.0.0", false)
	write(t, filepath.Join(rel, SumsFile), fmt.Sprintf("%s  %s\n", sum, name), 0o644)
	if err := Install(context.Background(), opts(p, rel)); err != nil {
		t.Fatal(err)
	}
	return p, State{Version: "1.0.0", Source: dist}, name, sum
}

func TestInstallOnSendsNothingToAMachineThatHasTheRelease(t *testing.T) {
	p, st, _, _ := installedHere(t)
	m := &machineFake{has: true, fail: -1}
	var out bytes.Buffer
	if err := InstallOn(context.Background(), m.run, "vps", p, st, &out); err != nil {
		t.Fatal(err)
	}
	if m.dirs != 0 || len(m.chunks) != 0 || m.install != nil {
		t.Fatalf("nothing is sent: %+v", m)
	}
	if !strings.Contains(out.String(), "on vps already") {
		t.Fatalf("output: %q", out.String())
	}
	if !strings.Contains(hasRelease, UsedFile) {
		t.Fatal("asking marks the release used there")
	}
}

func TestInstallOnSendsIntoItsOwnFolderAndInstallsBesideTheOthers(t *testing.T) {
	p, st, name, sum := installedHere(t)
	m := &machineFake{fail: -1}
	if err := InstallOn(context.Background(), m.run, "vps", p, st, io.Discard); err != nil {
		t.Fatal(err)
	}
	if len(m.chunks) != 2 || m.chunks[0] != chunk || m.chunks[1] != 10 {
		t.Fatalf("chunks: %v", m.chunks)
	}
	want := []string{name, sum, "herdr-tools-1.0.0-linux-amd64", "", "/home/me/.cache/herdr-tools/uploads/1"}
	if strings.Join(m.install, "|") != strings.Join(want, "|") {
		t.Fatalf("install args: %q, want %q (a folder source stays here)", m.install, want)
	}
	if m.sums != fmt.Sprintf("%s  %s\n", sum, name) {
		t.Fatalf("the machine gets the SHA256SUMS of the release: %q", m.sums)
	}
	if len(m.removed) != 1 || m.removed[0] != "/home/me/.cache/herdr-tools/uploads/1" {
		t.Fatalf("the folder goes however the install ended (the script's trap, then this): %v", m.removed)
	}
	if !strings.Contains(installUpload, "-keep-newer") || !strings.Contains(installUpload, "trap") {
		t.Fatal("the machine keeps a newer release in use and removes the folders however the install ends")
	}
}

func TestInstallOnRemovesItsFolderWhenSendingFails(t *testing.T) {
	p, st, _, _ := installedHere(t)
	m := &machineFake{fail: 1}
	if err := InstallOn(context.Background(), m.run, "vps", p, st, io.Discard); err == nil {
		t.Fatal("want the send's error")
	}
	if len(m.removed) != 1 || m.removed[0] != "/home/me/.cache/herdr-tools/uploads/1" {
		t.Fatalf("removed: %v", m.removed)
	}
	if m.install != nil {
		t.Fatal("nothing is installed from half an archive")
	}
}

func TestHasReleaseWantsEveryCLIThere(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".local/share/herdr-tools/versions/1.0.0")
	ask := func() string {
		cmd := exec.Command("sh", "-c", hasRelease, "1.0.0", "abc")
		cmd.Env = append(os.Environ(), "HOME="+home, "XDG_DATA_HOME=")
		out, _ := cmd.CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	write(t, filepath.Join(dir, "release.json"), "{}", 0o644)
	write(t, filepath.Join(dir, ArchiveFile), "abc", 0o644)
	if got := ask(); got != "no" {
		t.Fatalf("a folder without its CLI is sent again: %q", got)
	}
	for _, cli := range strings.Fields(releaseCLIs) {
		write(t, filepath.Join(dir, "bin", cli), "#!/bin/sh\n", 0o755)
	}
	if got := ask(); got != "yes" {
		t.Fatalf("got %q", got)
	}
	for _, cli := range strings.Fields(releaseCLIs) {
		path := filepath.Join(dir, "bin", cli)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if got := ask(); got != "no" {
			t.Fatalf("a release without %s is sent again: %q", cli, got)
		}
		write(t, path, "#!/bin/sh\n", 0o755)
	}
}

// jsonRelease is a release whose CLIs answer version as the real ones do.
func jsonRelease(t *testing.T, version string) string {
	t.Helper()
	dir := release(t, version, false)
	for _, cli := range []string{"ws", "herdr-agents", "herdr-bots"} {
		write(t, filepath.Join(dir, "bin", cli), "#!/bin/sh\necho '{\"version\":\""+version+"\",\"api\":1}'\n", 0o755)
	}
	return dir
}

func TestDoctorChecksTheReleaseItRunsFromAndCurrentApart(t *testing.T) {
	p := testPaths(t)
	t.Setenv("HOME", p.Home)
	shell := filepath.Join(p.Home, "shell")
	write(t, shell, "#!/bin/sh\necho '--model --config --disable --dangerously-bypass-approvals-and-sandbox --ephemeral --sandbox --skip-git-repo-check --color --output-last-message'\n", 0o755)
	t.Setenv("SHELL", shell)
	for _, v := range []string{"1.0.0", "2.0.0"} {
		if err := Install(context.Background(), opts(p, jsonRelease(t, v))); err != nil {
			t.Fatal(err)
		}
	}
	p.Running = p.version("1.0.0") // what the mods of a computer with 1.0.0 run here
	find := func() map[string]Check {
		out := map[string]Check{}
		for _, c := range Doctor(context.Background(), p) {
			out[c.Name] = c
		}
		return out
	}
	got := find()
	if c := got["current"]; !c.OK || !strings.HasPrefix(c.Detail, "2.0.0 in ") {
		t.Fatalf("current: %+v", c)
	}
	for name, want := range map[string]string{"release": "1.0.0 in ", "ws": "1.0.0 api 1", "herdr-agents": "1.0.0 api 1", "herdr-bots": "1.0.0 api 1", "rg": "rg 1.0.0"} {
		if c := got[name]; !c.OK || !strings.HasPrefix(c.Detail, want) {
			t.Fatalf("%s is of the release it runs from: %+v", name, c)
		}
	}
	if c := got["agent codex"]; c.OK || !strings.Contains(c.Detail, "--no-daemon") || strings.Contains(c.Detail, "commit messages") {
		t.Fatalf("missing bot flag: %+v", c)
	}
	bots := filepath.Join(p.Running, "bin/herdr-bots")
	for _, wrong := range []string{`{"version":"1.0.0","api":2}`, `{"version":"2.0.0","api":1}`} {
		write(t, bots, "#!/bin/sh\necho '"+wrong+"'\n", 0o755)
		if c := find()["herdr-bots"]; c.OK || !strings.Contains(c.Detail, "release 1.0.0 api 1") {
			t.Fatalf("wrong version or API: %+v", c)
		}
	}
	if err := os.Remove(filepath.Join(p.version("1.0.0"), "bin", "rg")); err != nil {
		t.Fatal(err)
	}
	if c := find()["rg"]; c.OK {
		t.Fatalf("1.0.0 lacks its rg, whatever 2.0.0 has: %+v", c)
	}
	// current gone: it says so, and still checks the release it runs from.
	if err := os.Remove(p.Current()); err != nil {
		t.Fatal(err)
	}
	if got := find(); got["current"].OK || !got["release"].OK || !got["ws"].OK {
		t.Fatalf("%+v", got)
	}
}

func TestThereArgvRunsTheReleaseInUseHereOnTheMachine(t *testing.T) {
	argv := ThereArgv("vps", "1.2.3", "doctor", "-json")
	got := strings.Join(argv, " ")
	if !strings.HasPrefix(got, "exec --on vps ") || !strings.HasSuffix(got, " versions/1.2.3 vps doctor -json") {
		t.Fatalf("argv: %s", got)
	}
	// The script itself, run here with sh in a home that has 1.2.3 and in one that has not.
	home := t.TempDir()
	run := func() (string, error) {
		cmd := exec.Command("sh", argv[7:]...) // after "sh"
		cmd.Env = append(os.Environ(), "HOME="+home, "XDG_DATA_HOME=")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run(); err == nil || !strings.Contains(out, "herdr-tools 1.2.3 is not on this machine: run herdr-tools install -on vps first") {
		t.Fatalf("%q %v", out, err)
	}
	write(t, filepath.Join(home, ".local/share/herdr-tools/versions/1.2.3/bin/herdr-tools"), "#!/bin/sh\necho \"ran $*\"\n", 0o755)
	if out, err := run(); err != nil || out != "ran doctor -json\n" {
		t.Fatalf("%q %v", out, err)
	}
	// "" runs the release in use there, which any install has.
	argv = ThereArgv("vps", "", "uninstall")
	if got := strings.Join(argv, " "); !strings.HasSuffix(got, " current vps uninstall") {
		t.Fatalf("argv: %s", got)
	}
	if out, err := run(); err == nil || !strings.Contains(out, "herdr-tools is not installed on this machine") {
		t.Fatalf("%q %v", out, err)
	}
	if err := os.Symlink(filepath.Join("versions", "1.2.3"), filepath.Join(home, ".local/share/herdr-tools/current")); err != nil {
		t.Fatal(err)
	}
	if out, err := run(); err != nil || out != "ran uninstall\n" {
		t.Fatalf("%q %v", out, err)
	}
}

func TestKeepNewerReplacesAReleaseInUseWhoseVersionDoesNotParse(t *testing.T) {
	p := testPaths(t)
	ctx := context.Background()
	if err := Install(ctx, opts(p, release(t, "dev", false))); err != nil {
		t.Fatal(err)
	}
	o := opts(p, release(t, "1.0.0", false))
	o.KeepNewer = true
	if err := Install(ctx, o); err != nil {
		t.Fatal(err)
	}
	if st, _ := ReadState(p); st.Version != "1.0.0" {
		t.Fatalf("a dev build is not newer: %+v", st)
	}
}

func TestRemoveVersionLeavesTheOtherReleasesAlone(t *testing.T) {
	p := testPaths(t)
	ctx := context.Background()
	for _, v := range []string{"1.0.0", "1.1.0"} {
		o := opts(p, release(t, v, false))
		o.KeepNewer = true
		if err := Install(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	if err := Install(ctx, opts(p, release(t, "1.2.0", false))); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-KeepUnused - time.Hour)
	_ = os.Chtimes(filepath.Join(p.version("1.0.0"), UsedFile), old, old)
	if err := RemoveVersion(p, "1.1.0", io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := versionNames(t, p); got != "1.0.0,1.2.0" {
		t.Fatalf("only 1.1.0 goes, even beside an unused one: %s", got)
	}
}

// shellRunner runs InstallOn's steps with sh on this computer, in home, as hc would there.
func shellRunner(t *testing.T, home string) Runner {
	return func(ctx context.Context, _ string, stdin io.Reader, argv ...string) (string, error) {
		if argv[0] == "uname" {
			return "Linux x86_64\n", nil
		}
		cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
		cmd.Env = append(os.Environ(), "HOME="+home, "XDG_DATA_HOME=")
		cmd.Stdin = stdin
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		if err := cmd.Run(); err != nil {
			return out.String(), fmt.Errorf("%v: %w: %s", argv, err, errb.String())
		}
		return out.String(), nil
	}
}

// fakeArchive is a Linux release archive whose herdr-tools "installs" by
// copying itself to versions/<version>/bin, and records the flags it was given.
func fakeArchive(t *testing.T, dist, version string) (string, string) {
	t.Helper()
	top := "herdr-tools-" + version + "-linux-amd64"
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" > \"$HOME/flags\"\n" +
		"[ \"$FAIL\" != 1 ] || exit 1\n" +
		"d=\"$HOME/.local/share/herdr-tools/versions/" + version + "\"\n" +
		"mkdir -p \"$d/bin\" && echo '{}' > \"$d/release.json\" && for c in " + releaseCLIs + "; do cp \"$0\" \"$d/bin/$c\"; done\n" +
		"cp \"$(dirname \"$0\")/../" + SumsFile + "\" \"$d/\"\n" +
		// The real install keeps -archive-sha256 in the release folder (ArchiveFile).
		"[ \"$3\" != -archive-sha256 ] || printf '%s\\n' \"$4\" > \"$d/" + ArchiveFile + "\"\n"
	name := top + ".tar.gz"
	tarGz(t, filepath.Join(dist, name), map[string]string{top + "/bin/herdr-tools": script})
	sum, _ := fileSHA256(filepath.Join(dist, name))
	return name, sum
}

func TestInstallOnScriptsRunInAShell(t *testing.T) {
	p := testPaths(t)
	dist := t.TempDir()
	name, sum := fakeArchive(t, dist, "1.0.0")
	rel := release(t, "1.0.0", false)
	write(t, filepath.Join(rel, SumsFile), fmt.Sprintf("%s  %s\n", sum, name), 0o644)
	if err := Install(context.Background(), opts(p, rel)); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "a home with spaces")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	st := State{Version: "1.0.0", Source: dist}
	var out bytes.Buffer
	if err := InstallOn(context.Background(), shellRunner(t, home), "vps", p, st, &out); err != nil {
		t.Fatal(err)
	}
	if flags := read(t, filepath.Join(home, "flags")); !strings.HasPrefix(flags, "install -keep-newer -archive-sha256 "+sum+" -from ") {
		t.Fatalf("flags: %q", flags)
	}
	release := filepath.Join(home, ".local", "share", "herdr-tools", "versions", "1.0.0")
	if got := strings.TrimSpace(read(t, filepath.Join(release, ArchiveFile))); got != sum {
		t.Fatalf("the archive's SHA-256 is recorded: %q", got)
	}
	// So the machine can install it on others itself (A to B to C).
	if got := parseSums([]byte(read(t, filepath.Join(release, SumsFile))))[name]; got != sum {
		t.Fatalf("the release there keeps its %s: %q", SumsFile, got)
	}
	leftovers, _ := filepath.Glob(filepath.Join(home, ".cache", "herdr-tools", "uploads", "*"))
	unpacked, _ := filepath.Glob(filepath.Join(home, ".local", "share", "herdr-tools", "staging", "unpack-*"))
	if len(leftovers)+len(unpacked) != 0 {
		t.Fatalf("the install removes its folders: %v %v", leftovers, unpacked)
	}
	// The same archive again: nothing is sent, and the release is marked used.
	out.Reset()
	if err := InstallOn(context.Background(), shellRunner(t, home), "vps", p, st, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "already") {
		t.Fatalf("output: %q", out.String())
	}
	if !usedSince(release, time.Now().Add(-time.Minute)) {
		t.Fatal("asking marks the release used")
	}
	// A release rebuilt under the same version has another archive: it is sent again.
	write(t, filepath.Join(release, ArchiveFile), "an older build\n", 0o644)
	out.Reset()
	if err := InstallOn(context.Background(), shellRunner(t, home), "vps", p, st, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "already") {
		t.Fatal("a rebuilt release must be sent again")
	}
}

func TestInstallOnRemovesItsFoldersWhenTheInstallThereFails(t *testing.T) {
	p := testPaths(t)
	dist := t.TempDir()
	name, sum := fakeArchive(t, dist, "1.0.0")
	rel := release(t, "1.0.0", false)
	write(t, filepath.Join(rel, SumsFile), fmt.Sprintf("%s  %s\n", sum, name), 0o644)
	if err := Install(context.Background(), opts(p, rel)); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("FAIL", "1")
	if err := InstallOn(context.Background(), shellRunner(t, home), "vps", p, State{Version: "1.0.0", Source: dist}, io.Discard); err == nil {
		t.Fatal("want the install's failure")
	}
	leftovers, _ := filepath.Glob(filepath.Join(home, ".cache", "herdr-tools", "uploads", "*"))
	unpacked, _ := filepath.Glob(filepath.Join(home, ".local", "share", "herdr-tools", "staging", "unpack-*"))
	if len(leftovers)+len(unpacked) != 0 {
		t.Fatalf("a failed install removes its folders too: %v %v", leftovers, unpacked)
	}
}

func TestInstallKeepsTheArchivesSHA256WithTheRelease(t *testing.T) {
	p := testPaths(t)
	o := opts(p, release(t, "1.0.0", false))
	o.ArchiveSHA256 = "abc123"
	if err := Install(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(p.version("1.0.0"), ArchiveFile)); got != "abc123\n" {
		t.Fatalf("%q", got)
	}
	// Beside a newer release too.
	if err := Install(context.Background(), opts(p, release(t, "2.0.0", false))); err != nil {
		t.Fatal(err)
	}
	o = opts(p, release(t, "1.5.0", false))
	o.KeepNewer, o.ArchiveSHA256 = true, "def456"
	if err := Install(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(p.version("1.5.0"), ArchiveFile)); got != "def456\n" {
		t.Fatalf("%q", got)
	}
}

func TestEachReleaseInstallsItsLSPPackagesFromItsOwnSource(t *testing.T) {
	p := testPaths(t)
	ctx := context.Background()
	o := opts(p, release(t, "2.0.0", false))
	o.Source = "https://example.com/v2.0.0"
	if err := Install(ctx, o); err != nil {
		t.Fatal(err)
	}
	o = opts(p, release(t, "1.0.0", false))
	o.Source, o.KeepNewer = "https://example.com/v1.0.0", true
	if err := Install(ctx, o); err != nil {
		t.Fatal(err)
	}
	st, _ := ReadState(p)
	if got := releaseSource(p, st); got != "https://example.com/v2.0.0" {
		t.Fatalf("the release in use: %q", got)
	}
	pinned := p
	pinned.Running = p.version("1.0.0")
	if got := releaseSource(pinned, st); got != "https://example.com/v1.0.0" {
		t.Fatalf("the release beside it keeps its own source: %q", got)
	}
	// Sent without an https source: none, not the source of another release.
	o = opts(p, release(t, "1.5.0", false))
	o.Source, o.KeepNewer = "", true
	if err := Install(ctx, o); err != nil {
		t.Fatal(err)
	}
	pinned.Running = p.version("1.5.0")
	if got := releaseSource(pinned, st); got != "" {
		t.Fatalf("no source of its own: %q", got)
	}
	// A release in use placed before releases kept a source has state.json's.
	_ = os.Remove(filepath.Join(p.version("2.0.0"), SourceFile))
	if got := releaseSource(p, st); got != "https://example.com/v2.0.0" {
		t.Fatalf("%q", got)
	}
}

func TestANewerReleaseSentWithoutASourceDoesNotTakeTheOldOnes(t *testing.T) {
	p := testPaths(t)
	ctx := context.Background()
	o := opts(p, release(t, "1.0.0", false))
	o.Source = "https://example.com/v1.0.0"
	if err := Install(ctx, o); err != nil {
		t.Fatal(err)
	}
	o = opts(p, release(t, "2.0.0", false))
	o.Source, o.KeepNewer = "", true
	if err := Install(ctx, o); err != nil {
		t.Fatal(err)
	}
	st, _ := ReadState(p)
	if st.Version != "2.0.0" || st.Source != "" || releaseSource(p, st) != "" {
		t.Fatalf("state %+v, source %q", st, releaseSource(p, st))
	}
}

func TestAReinstallOfTheSameVersionKeepsItsSource(t *testing.T) {
	p := testPaths(t)
	ctx := context.Background()
	o := opts(p, release(t, "1.0.0", false))
	o.Source = "https://example.com/v1.0.0"
	if err := Install(ctx, o); err != nil {
		t.Fatal(err)
	}
	o = opts(p, release(t, "1.0.0", false))
	o.Source = ""
	if err := Install(ctx, o); err != nil {
		t.Fatal(err)
	}
	st, _ := ReadState(p)
	if st.Source != "https://example.com/v1.0.0" || releaseSource(p, st) != "https://example.com/v1.0.0" {
		t.Fatalf("state %+v, source %q", st, releaseSource(p, st))
	}
	// The same version sent with -keep-newer and a source records it.
	o = opts(p, release(t, "1.0.0", false))
	o.Source, o.KeepNewer = "https://example.com/v1.0.0-again", true
	if err := Install(ctx, o); err != nil {
		t.Fatal(err)
	}
	if st, _ := ReadState(p); releaseSource(p, st) != "https://example.com/v1.0.0-again" {
		t.Fatalf("%q", releaseSource(p, st))
	}
}

func TestAnotherReleaseWithoutASourceDoesNotTakeTheRecordedOne(t *testing.T) {
	p := testPaths(t)
	ctx := context.Background()
	o := opts(p, release(t, "1.0.0", false))
	o.Source = "https://example.com/v1.0.0"
	if err := Install(ctx, o); err != nil {
		t.Fatal(err)
	}
	o = opts(p, release(t, "1.1.0", false))
	o.Source = ""
	if err := Install(ctx, o); err != nil {
		t.Fatal(err)
	}
	if st, _ := ReadState(p); st.Source != "" || releaseSource(p, st) != "" {
		t.Fatalf("1.1.0's packages are not 1.0.0's: %+v %q", st, releaseSource(p, st))
	}
}

func TestLockNamesKeepMachinesApart(t *testing.T) {
	if lockName("vps") != "vps" || lockName("build-box.lan") != "build-box.lan" {
		t.Fatal("a plain name stays as it is")
	}
	if a, b := lockName("a b"), lockName("a_b"); a == b || strings.ContainsAny(a, " /") {
		t.Fatalf("%q %q", a, b)
	}
	if a, b := lockName("Box"), lockName("box"); a == b || strings.ToLower(a) == strings.ToLower(b) {
		t.Fatalf("names apart on a file system that ignores case: %q %q", a, b)
	}
}

func TestUninstallStopsTheDaemonOfEveryRelease(t *testing.T) {
	p := testPaths(t)
	ctx := context.Background()
	for _, v := range []string{"1.0.0", "2.0.0"} {
		o := opts(p, release(t, v, false))
		o.KeepNewer = true
		if err := Install(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	var stopped []string
	stopOne = func(_ context.Context, one Paths) error {
		rel, err := runningRelease(one) // each stop runs that release's own lspd
		stopped = append(stopped, rel.Version)
		if rel.Version == "1.0.0" {
			return errors.New("a broken folder")
		}
		return err
	}
	t.Cleanup(func() { stopOne = StopDaemon })
	var out bytes.Buffer
	if err := Uninstall(ctx, p, &out, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Join(stopped, ",") != "1.0.0,2.0.0" {
		t.Fatalf("stopped %v", stopped)
	}
	if !strings.Contains(out.String(), "daemon of 1.0.0 did not stop") {
		t.Fatalf("a release not in use that does not stop is said, and the uninstall goes on: %q", out.String())
	}
	// The release in use failing to stop holds the uninstall up.
	q := testPaths(t)
	if err := Install(ctx, opts(q, release(t, "3.0.0", false))); err != nil {
		t.Fatal(err)
	}
	stopOne = func(context.Context, Paths) error { return errors.New("busy") }
	if err := Uninstall(ctx, q, io.Discard, nil); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("want the stop's error: %v", err)
	}
}
