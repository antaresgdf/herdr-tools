// Command herdr-tools installs, checks and removes a herdr-tools release, and
// runs the code mod's language-server daemon, its on-demand packages and its
// diagram renderer.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/fsops"
	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/install"
	"herdr-tools/ws/internal/sessions"
	"herdr-tools/ws/internal/unlock"
	"herdr-tools/ws/internal/version"
)

// conflictCode: fs write found the file changed since the editor read it.
const conflictCode = 4

const usage = `usage: herdr-tools <command> [flags]

commands:
  install -from DIR [-source DIST|URL]
                        install the release in DIR (the mods' install script runs this)
  install -on MACHINE   install the release in use on a machine of hc machine ls
  install -from DIR -keep-newer
                        install beside a newer release in use, which stays
  doctor [-json] [-on MACHINE]
                        check the installed release, here or on a machine
  uninstall [-version V] [-on MACHINE]
                        remove what herdr-tools installed, or one release not in use
  fs read [-limit N] PATH
                        "KIND SIZE STAMP" (text, binary, large, missing, dir), then a text file's bytes
  fs stat PATH...       each path's kind, size and stamp: size, mtime, inode, ctime (JSON)
  fs ls DIR             DIR's sub-folders, git checkouts and ws projects marked (JSON; ~ is home)
  fs write [-expect STAMP | -new] [-size N] PATH
                        write stdin to PATH whole, keeping its mode, only over the file
                        last read (code 4 and its stat otherwise), only when N bytes
                        came (-size); prints the new stat
  lsp ensure|stop|status
                        the language-server daemon of the code mod
  lsp install [-source S] NAME...
                        install packages (a language server brings the Node runtime), from
                        where the release came, or S (a folder or an https URL)
  lsp install -on MACHINE NAME...
                        install them on a machine for the release in use here; from a folder
                        release this computer sends the archives the machine lacks
  lsp install -missing NAME...
                        the archives an install would bring (JSON), installing nothing
  lsp ls                list the packages
  lsp remote -on MACHINE
                        the daemon on a machine (started in a terminal of hc there), reached
                        through a port forwarded on hc's ssh connection: local port and token (JSON)
  diagram [-appearance light|dark] [-browser] [-out FILE] [--] SOURCE
                        render a Mermaid diagram to SVG (package merman): on stdout,
                        or written whole to FILE; -browser: an HTML page, text as text
  diagram -png [-region X,Y,W,H] (-px WxH | -max N) -out FILE [--] SOURCE
                        a sharp PNG of the diagram or a part of it; prints its viewBox
  unlock [KEY]          add an SSH key to this machine's agent, its passphrase on stdin
  unlock -on MACHINE [KEY]
                        the same there, for the mods' dialog: prints the loopback port and the
                        token (JSON) with which one connection gives the passphrase
  login -check MACHINE  connect a machine of hc machine ls if the keys here are enough; else what
                        it can be logged in to with: the server's methods, the SSH keys here (JSON)
  login [-key FILE [-keychain]] MACHINE
                        log in with a key (its passphrase; -keychain keeps that in the macOS
                        Keychain) or a password, taken as unlock -on takes it
  update -check -on MACHINE
                        compare a machine of hc machine ls with this computer, part by part:
                        Herdr core, herdr-tools, the mods of Herdr there, the agents (JSON)
  update -on MACHINE -step PART
                        bring one part up to this computer: core (hc machine update), tools
                        (install -on), mods (from this computer's Herdr, the ones there to a
                        backup), or an agent's key (claude, codex: its own update command)
  update -agents        this machine's agents: installed, version, missing flags, running (JSON)
  update -agent KEY     run the agent's own update command here, unless it runs now
  session-hook          what Claude Code and Codex run when a session starts (Agent activity →
                        Sessions turns it on): names the session on its Herdr terminal
  version               the build and the API it offers the mods (JSON)

Exit codes: 0 done, 1 failed, 2 usage, 3 a package is not installed, 4 fs write: the file changed,
5 lsp remote: no ssh connection to the machine, 6 lsp remote, lsp install -on: the release is not on the machine.
doctor -on and uninstall -on pass on the code of the run there (97: that release is not there;
hc's own failures have their own codes).
`

var errUsage = errors.New("usage")

func main() {
	if os.Getenv(unlock.AskpassEnv) != "" { // ssh-add asks for the passphrase (unlock.Key)
		os.Exit(unlock.Answer(os.Stdin, os.Stdout))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

type cli struct {
	ctx            context.Context
	stdin          io.Reader
	stdout, stderr io.Writer
	paths          install.Paths
}

// stdin is what fs write reads; tests replace it.
var stdin io.Reader = os.Stdin

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprint(stderr, usage)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	paths, err := install.DefaultPaths()
	if err == nil {
		if exe, xerr := os.Executable(); xerr == nil {
			paths.Pin(exe)
		}
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "herdr-tools:", err)
		return 1
	}
	c := &cli{ctx: ctx, stdin: stdin, stdout: stdout, stderr: stderr, paths: paths}
	var cmdErr error
	switch args[0] {
	case "install":
		cmdErr = c.install(args[1:])
	case "doctor":
		cmdErr = c.doctor(args[1:])
	case "uninstall":
		cmdErr = c.uninstall(args[1:])
	case "lsp":
		cmdErr = c.lsp(args[1:])
	case "diagram":
		cmdErr = c.diagram(args[1:])
	case "fs":
		cmdErr = c.fs(args[1:])
	case "unlock":
		cmdErr = c.unlock(args[1:])
	case "login":
		cmdErr = c.login(args[1:])
	case "update":
		cmdErr = c.update(args[1:])
	case "session-hook":
		cmdErr = c.sessionHook()
	case "version":
		cmdErr = json.NewEncoder(stdout).Encode(version.Get())
	default:
		_, _ = fmt.Fprintf(stderr, "herdr-tools: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
	var exit *exitError
	switch {
	case cmdErr == nil:
		return 0
	case errors.Is(cmdErr, flag.ErrHelp):
		return 0
	case errors.Is(cmdErr, errUsage):
		return 2
	case errors.As(cmdErr, &exit):
		return exit.code // the daemon's CLI already said why
	case errors.Is(cmdErr, install.ErrNotInstalled):
		_, _ = fmt.Fprintln(stderr, "herdr-tools:", cmdErr)
		return install.NotInstalledCode
	case errors.Is(cmdErr, install.ErrNoSSH):
		_, _ = fmt.Fprintln(stderr, "herdr-tools:", cmdErr)
		return install.NoSSHCode
	case errors.Is(cmdErr, install.ErrReleaseGone):
		_, _ = fmt.Fprintln(stderr, "herdr-tools:", cmdErr)
		return install.ReleaseGoneCode
	default:
		_, _ = fmt.Fprintln(stderr, "herdr-tools:", cmdErr)
		return 1
	}
}

// exitError passes on the exit code of a program herdr-tools ran.
type exitError struct{ code int }

func (e *exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

func (c *cli) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("herdr-tools "+name, flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	return fs
}

func (c *cli) parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return flag.ErrHelp
		}
		return errUsage
	}
	// An empty value is an unset variable in a script, not a flag left out:
	// uninstall -on "" must not mean here, nor -version "" everything.
	empty := ""
	fs.Visit(func(f *flag.Flag) {
		if f.Value.String() == "" && empty == "" {
			empty = f.Name
		}
	})
	if empty != "" {
		return c.usageError("-" + empty + " is empty: give it a value or leave it out")
	}
	return nil
}

func (c *cli) usageError(msg string) error {
	_, _ = fmt.Fprintf(c.stderr, "herdr-tools: %s\n", msg)
	return errUsage
}

func (c *cli) install(args []string) error {
	fs := c.flags("install")
	from := fs.String("from", "", "the release folder to install")
	source := fs.String("source", "", "the dist folder or URL it came from (LSP packages and other machines' archives come from it)")
	on := fs.String("on", "", "install the release in use on this machine (hc machine ls)")
	keepNewer := fs.Bool("keep-newer", false, "leave a newer release in use and put this one beside it (install -on does so on the machine)")
	archiveSHA := fs.String("archive-sha256", "", "the SHA-256 of the archive DIR came from, kept with the release (install -on passes it)")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return c.usageError("install takes flags only")
	}
	if *on != "" {
		if *from != "" || *source != "" || *keepNewer || *archiveSHA != "" {
			return c.usageError("-on takes no other flags: it installs the release in use, from where it came")
		}
		st, err := install.ReadState(c.paths)
		if err != nil {
			return err
		}
		return install.InstallOn(c.ctx, install.HC, *on, c.paths, st, c.stdout)
	}
	if *from == "" {
		return c.usageError("name the release folder with -from")
	}
	src := *source
	if src != "" && !isURL(src) {
		abs, err := filepath.Abs(src)
		if err != nil {
			return err
		}
		src = abs
	}
	return install.Install(c.ctx, install.Options{From: *from, Source: src, Paths: c.paths, Out: c.stdout, KeepNewer: *keepNewer, ArchiveSHA256: *archiveSHA})
}

func isURL(s string) bool {
	return len(s) > 8 && (s[:7] == "http://" || s[:8] == "https://")
}

func (c *cli) doctor(args []string) error {
	fs := c.flags("doctor")
	asJSON := fs.Bool("json", false, "print JSON")
	on := fs.String("on", "", "check the release on this machine (hc machine ls) instead")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return c.usageError("doctor takes flags only")
	}
	if *on != "" {
		if *asJSON {
			return c.onMachine(*on, "doctor", "-json")
		}
		return c.onMachine(*on, "doctor")
	}
	checks := install.Doctor(c.ctx, c.paths)
	if *asJSON {
		if err := json.NewEncoder(c.stdout).Encode(checks); err != nil {
			return err
		}
	} else {
		for _, ch := range checks {
			mark := "ok  "
			if !ch.OK {
				mark = "FAIL"
			}
			_, _ = fmt.Fprintf(c.stdout, "%s %-22s %s\n", mark, ch.Name, ch.Detail)
		}
	}
	if !install.Healthy(checks) {
		return errors.New("some checks failed")
	}
	return nil
}

func (c *cli) uninstall(args []string) error {
	fs := c.flags("uninstall")
	on := fs.String("on", "", "uninstall on this machine (hc machine ls) instead")
	version := fs.String("version", "", "remove only this release, one not in use")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	// "uninstall vps -version 1.0.0": flags after a name are not read, and all of it would go.
	if fs.NArg() > 0 {
		return c.usageError("uninstall takes flags only, nothing was removed: " + fs.Arg(0))
	}
	if *on != "" {
		// The release in use there removes: it is there whatever this computer runs.
		if *version == "" {
			return c.onMachineWith(*on, "", "uninstall")
		}
		return c.onMachineWith(*on, "", "uninstall", "-version", *version)
	}
	if *version != "" {
		return install.RemoveVersion(c.paths, *version, c.stdout)
	}
	if err := install.Uninstall(c.ctx, c.paths, c.stdout, nil); err != nil {
		return err
	}
	return c.removeSessionHooks()
}

func (c *cli) update(args []string) error {
	fs := c.flags("update")
	on := fs.String("on", "", "the machine (hc machine ls) to compare or update")
	check := fs.Bool("check", false, "with -on: compare the machine with this computer (JSON)")
	step := fs.String("step", "", "with -on: the part to bring up to this computer: core, tools, mods, claude or codex")
	agents := fs.Bool("agents", false, "this machine's agents (JSON)")
	key := fs.String("agent", "", "run this agent's own update command here")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return c.usageError("update takes flags only")
	}
	switch {
	case *agents && *on == "" && !*check && *step == "" && *key == "":
		facts, err := agent.Facts(c.ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(c.stdout).Encode(facts)
	case *key != "" && *on == "" && !*check && *step == "" && !*agents:
		spec, ok := agent.Lookup(*key)
		if !ok {
			return c.usageError(fmt.Sprintf("no agent %q", *key))
		}
		return spec.Update(c.ctx, c.stdout)
	case *on != "" && *check != (*step != "") && !*agents && *key == "":
		u, err := c.updater(*on)
		if err != nil {
			return err
		}
		if *step != "" {
			return u.Step(c.ctx, *step)
		}
		report, err := u.Check(c.ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(c.stdout).Encode(report)
	}
	return c.usageError("update takes -on MACHINE with -check or -step PART, or -agents, or -agent KEY")
}

func (c *cli) updater(machine string) (install.Updater, error) {
	st, err := install.ReadState(c.paths)
	if err != nil {
		return install.Updater{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return install.Updater{}, err
	}
	return install.Updater{
		Machine: machine, Paths: c.paths, State: st, Run: install.HC, Here: runCmd,
		HerdrHome: install.HerdrHome(home), Pause: time.Sleep, Out: c.stdout,
	}, nil
}

// removeSessionHooks takes back what the Sessions page put into the agents'
// settings: the program the hooks run is gone.
func (c *cli) removeSessionHooks() error {
	h, err := sessions.DefaultHomes()
	if err != nil {
		return err
	}
	hooks, err := h.Hooks()
	if err != nil {
		return err
	}
	for _, hook := range hooks {
		if !hook.On {
			continue
		}
		if err := h.SetHook(c.ctx, hook.Agent, false); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(c.stdout, "removed the session hook from %s\n", hook.File)
	}
	return nil
}

// sessionHook runs inside Claude Code and Codex. What it prints would go into
// the conversation, so only an error is printed, to stderr, and the agent goes on.
func (c *cli) sessionHook() error {
	ctx, cancel := context.WithTimeout(c.ctx, 8*time.Second)
	defer cancel()
	return sessions.Label(ctx, hcx.Client{}, c.stdin, os.Getenv("HC_TERMINAL_ID"), os.Getppid())
}

// fs reads, stats and writes files for the editor on another machine (package fsops).
func (c *cli) fs(args []string) error {
	if len(args) == 0 {
		return c.usageError("fs read|stat|ls|write")
	}
	fs := c.flags("fs " + args[0])
	switch args[0] {
	case "read":
		limit := fs.Int64("limit", 7<<20, "the largest text file to print; a larger one is \"large\"")
		if err := c.parse(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return c.usageError("fs read takes one path")
		}
		return fsops.Read(fs.Arg(0), *limit, c.stdout)
	case "ls":
		if err := c.parse(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return c.usageError("fs ls takes one folder")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		list, err := fsops.List(fs.Arg(0), home)
		if err != nil {
			return err
		}
		return json.NewEncoder(c.stdout).Encode(list)
	case "stat":
		if err := c.parse(fs, args[1:]); err != nil {
			return err
		}
		stats, err := fsops.StatAll(fs.Args())
		if err != nil {
			return err
		}
		return json.NewEncoder(c.stdout).Encode(stats)
	case "write":
		expect := fs.String("expect", "", "the stamp of the file last read (fs read, fs stat)")
		create := fs.Bool("new", false, "the file must not exist yet")
		size := fs.Int64("size", -1, "the bytes stdin brings: fewer (a sender killed) write nothing")
		if err := c.parse(fs, args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 || (*expect == "") == !*create {
			return c.usageError("fs write takes -expect STAMP or -new, and one path")
		}
		st, err := fsops.Write(fs.Arg(0), *expect, *size, c.stdin,
			func() (func(), error) { return install.LockWrites(c.paths) })
		if errors.Is(err, fsops.ErrConflict) {
			_ = json.NewEncoder(c.stdout).Encode(st)
			return &exitError{code: conflictCode}
		}
		if err != nil {
			return err
		}
		return json.NewEncoder(c.stdout).Encode(st)
	}
	return c.usageError("fs read|stat|ls|write")
}

// runCmd runs a program here and gives its output and exit code (install.Cmd).
// A run that worked gives its stdout only (JSON to read); one that failed
// gives stderr too, to say why.
func runCmd(ctx context.Context, program string, args ...string) (string, int, error) {
	cmd := exec.CommandContext(ctx, program, args...)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err := cmd.Run()
	var exited *exec.ExitError
	if errors.As(err, &exited) {
		return out.String() + errOut.String(), exited.ExitCode(), nil
	}
	if err != nil {
		return out.String() + errOut.String(), -1, err
	}
	return out.String(), 0, nil
}

// onMachine runs herdr-tools args on machine through hc, with the release in
// use here (the one the mods run there), and passes on what it prints and its exit code.
func (c *cli) onMachine(machine string, args ...string) error {
	st, err := install.ReadState(c.paths)
	if err != nil {
		return err
	}
	if st.Version == "" {
		return errors.New("install herdr-tools here first")
	}
	return c.onMachineWith(machine, st.Version, args...)
}

// onMachineWith runs herdr-tools args on machine with release version there,
// "" for the one in use there.
func (c *cli) onMachineWith(machine, version string, args ...string) error {
	var err error
	cmd := exec.CommandContext(c.ctx, "hc", install.ThereArgv(machine, version, args...)...)
	cmd.Stdout, cmd.Stderr = c.stdout, c.stderr
	err = cmd.Run()
	var exited *exec.ExitError
	if errors.As(err, &exited) {
		return &exitError{code: exited.ExitCode()}
	}
	return err
}

func (c *cli) diagram(args []string) error {
	fs := c.flags("diagram")
	appearance := fs.String("appearance", "light", "the diagram's look: light or dark")
	browser := fs.Bool("browser", false, "an HTML page for a browser: the text stays text, on the diagram's background")
	png := fs.Bool("png", false, "a PNG of the diagram or of -region, sharp at its size; prints the diagram's viewBox as JSON")
	region := fs.String("region", "", "with -png: the part to draw, x,y,width,height in the diagram's viewBox units")
	px := fs.String("px", "", "with -png: the PNG's size, WIDTHxHEIGHT pixels")
	maxSide := fs.Int("max", 0, "with -png: the PNG's longer side in pixels, keeping the proportions")
	out := fs.String("out", "", "write to this absolute path, whole, instead of stdout (required with -png)")
	if err := c.parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return c.usageError("diagram takes the Mermaid source as its one argument")
	}
	source := fs.Arg(0)
	if !*png {
		if *region != "" || *px != "" || *maxSide != 0 {
			return c.usageError("-region, -px and -max go with -png")
		}
		form := install.ForHerdr
		if *browser {
			form = install.ForBrowser
		}
		data, err := install.RenderDiagram(c.ctx, c.paths, source, *appearance, form, c.stderr)
		if err != nil {
			return rendererExit(err)
		}
		if *out != "" {
			return install.WriteDiagram(*out, data)
		}
		_, err = c.stdout.Write(data)
		return err
	}
	if *browser || *out == "" || (*px == "") == (*maxSide == 0) {
		return c.usageError("-png needs -out and one of -px or -max, and no -browser")
	}
	r, err := parseRegion(*region, *px, *maxSide)
	if err != nil {
		return c.usageError(err.Error())
	}
	data, whole, err := install.RenderRegion(c.ctx, c.paths, source, *appearance, r, c.stderr)
	if err != nil {
		return rendererExit(err)
	}
	if err := install.WriteDiagram(*out, data); err != nil {
		return err
	}
	return json.NewEncoder(c.stdout).Encode(map[string][4]float64{"viewBox": {whole.X, whole.Y, whole.Width, whole.Height}})
}

// parseRegion reads -region (x,y,width,height; empty: the whole diagram),
// -px (WIDTHxHEIGHT) and -max.
func parseRegion(region, px string, maxSide int) (install.Region, error) {
	r := install.Region{Max: maxSide}
	if region != "" {
		f := strings.Split(region, ",")
		if len(f) != 4 {
			return r, fmt.Errorf("-region %q: x,y,width,height", region)
		}
		var n [4]float64
		for i, s := range f {
			v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
			if err != nil {
				return r, fmt.Errorf("-region %q: %v", region, err)
			}
			n[i] = v
		}
		r.Box = install.Box{X: n[0], Y: n[1], Width: n[2], Height: n[3]}
	}
	if px != "" {
		w, h, ok := strings.Cut(px, "x")
		width, err1 := strconv.Atoi(w)
		height, err2 := strconv.Atoi(h)
		if !ok || err1 != nil || err2 != nil {
			return r, fmt.Errorf("-px %q: WIDTHxHEIGHT", px)
		}
		r.Width, r.Height = width, height
	}
	return r, nil
}

// rendererExit turns a failed render into exit code 1: the renderer already
// said why on stderr, and its own codes must not read as herdr-tools' (2
// usage, 3 not installed), nor a signal's -1 as 255.
func rendererExit(err error) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return &exitError{code: 1}
	}
	return err
}

func (c *cli) lsp(args []string) error {
	if len(args) == 0 {
		return c.usageError("lsp needs a command: ensure, connect, stop, status, serve, install, ls, remote")
	}
	switch args[0] {
	case "ensure", "connect", "stop", "status", "serve":
		if len(args) > 1 {
			return c.usageError("lsp " + args[0] + " takes no arguments")
		}
		err := install.RunDaemonCLI(c.ctx, c.paths, args[0], c.stdout, c.stderr)
		var exit interface{ ExitCode() int }
		if errors.As(err, &exit) {
			return &exitError{code: exit.ExitCode()}
		}
		return err
	case "install":
		fs := c.flags("lsp install")
		on := fs.String("on", "", "install them on this machine (hc machine ls), for the release in use here")
		source := fs.String("source", "", "the folder or https URL to take the archives from (default: where the release came from)")
		missing := fs.Bool("missing", false, "print the archives the install would bring as JSON, and install nothing")
		if err := c.parse(fs, args[1:]); err != nil {
			return err
		}
		names := fs.Args()
		for _, n := range names {
			if strings.HasPrefix(n, "-") {
				return c.usageError("lsp install takes its flags before the package names: " + n)
			}
		}
		if (*on != "" && (*source != "" || *missing)) || (*missing && *source != "") {
			return c.usageError("lsp install takes one of -on, -source and -missing")
		}
		if len(names) == 0 {
			return c.usageError("name the packages to install (herdr-tools lsp ls)")
		}
		switch {
		case *on != "":
			st, err := install.ReadState(c.paths)
			if err != nil {
				return err
			}
			return install.InstallPackagesOn(c.ctx, runCmd, install.HC, c.paths, st, *on, names, c.stdout)
		case *missing:
			files, err := install.MissingPackages(c.paths, names)
			if err != nil {
				return err
			}
			return json.NewEncoder(c.stdout).Encode(files)
		}
		return install.InstallPackages(c.ctx, c.paths, names, *source, c.stdout)
	case "remote":
		fs := c.flags("lsp remote")
		on := fs.String("on", "", "the machine (hc machine ls) whose language servers to reach")
		if err := c.parse(fs, args[1:]); err != nil {
			return err
		}
		if *on == "" || fs.NArg() > 0 {
			return c.usageError("lsp remote takes -on MACHINE")
		}
		st, err := install.ReadState(c.paths)
		if err != nil {
			return err
		}
		if st.Version == "" {
			return errors.New("install herdr-tools here first")
		}
		info, err := install.RemoteLSP(c.ctx, runCmd, install.ProbeID, c.paths, install.HCSockets(c.paths.Home), st.Version, *on)
		if err != nil {
			return err
		}
		return json.NewEncoder(c.stdout).Encode(info)
	case "ls":
		pkgs, err := install.ListPackages(c.paths)
		if err != nil {
			return err
		}
		return json.NewEncoder(c.stdout).Encode(pkgs)
	default:
		return c.usageError(fmt.Sprintf("unknown lsp command %q", args[0]))
	}
}
