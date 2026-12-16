// Package install puts a herdr-tools release on this computer and takes it
// away: the CLIs and the language-server daemon under the data folder, links
// to them in ~/.local/bin, git where the computer has none, and ~/.local/bin
// in the login shell's PATH when it lacks it. The mods, the layout and the
// keys come into Herdr the way its gallery brings them, not from here. It
// changes only what it put there itself and refuses, before changing
// anything, when a name is taken.
package install

import (
	"errors"
	"os"
	"path/filepath"
)

// Paths are the folders a release goes to.
type Paths struct {
	Home   string // the person's home: where the login shell's profile files are
	Data   string // ${XDG_DATA_HOME:-~/.local/share}/herdr-tools
	State  string // ${XDG_STATE_HOME:-~/.local/state}/herdr-tools: the daemon's state and log
	BinDir string // ~/.local/bin: links to the CLIs people run themselves
	// Running is the release folder of the running herdr-tools when it runs
	// from versions/<v> (Pin): another computer's mods run it there by its
	// version, and its language servers are that release's. "" is current.
	Running string
}

// InUse is the release whose lspd, Node and packages this run uses: the running one, else current.
func (p Paths) InUse() string {
	if p.Running != "" {
		return p.Running
	}
	return p.Current()
}

// Pin sets Running from the executable: a herdr-tools in versions/<v>/bin
// (by a link, as ~/.local/bin and current are, or by its path) runs that release.
func (p *Paths) Pin(executable string) {
	exe, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return
	}
	release := filepath.Dir(filepath.Dir(exe))
	versions, err := filepath.EvalSymlinks(p.versions())
	if err == nil && filepath.Dir(release) == versions {
		p.Running = release
	}
}

// DefaultPaths reads the environment as the XDG spec does.
func DefaultPaths() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(home, ".local", "share")
	}
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		state = filepath.Join(home, ".local", "state")
	}
	if !filepath.IsAbs(data) || !filepath.IsAbs(state) {
		return Paths{}, errors.New("XDG_DATA_HOME and XDG_STATE_HOME must be absolute paths")
	}
	return Paths{
		Home:   home,
		Data:   filepath.Join(data, "herdr-tools"),
		State:  filepath.Join(state, "herdr-tools"),
		BinDir: filepath.Join(home, ".local", "bin"),
	}, nil
}

func (p Paths) versions() string        { return filepath.Join(p.Data, "versions") }
func (p Paths) version(v string) string { return filepath.Join(p.versions(), v) }

// Current is the link to the release in use: what the mods run.
func (p Paths) Current() string { return filepath.Join(p.Data, "current") }

// BotsDir is shared by hooks and the CLI even when their XDG settings differ.
func BotsDir(home string) string { return filepath.Join(home, ".local/share/herdr-bots") }

// LSP holds the language-server packages, shared by releases.
func (p Paths) LSP() string { return filepath.Join(p.Data, "lsp") }

func (p Paths) statePath() string { return filepath.Join(p.Data, "state.json") }
func (p Paths) lockPath() string  { return filepath.Join(filepath.Dir(p.Data), ".herdr-tools.lock") }
func (p Paths) writesLockPath() string {
	return filepath.Join(filepath.Dir(p.Data), ".herdr-tools-fs.lock")
}
func (p Paths) staging() string { return filepath.Join(p.Data, "staging") }

// ours says whether link is a link herdr-tools made: one into its data folder.
func (p Paths) ours(link string) bool {
	target, err := os.Readlink(link)
	return err == nil && len(target) > len(p.Data) && target[:len(p.Data)+1] == p.Data+string(filepath.Separator)
}

// LinkedCLIs are the CLIs linked into BinDir for people to run.
var LinkedCLIs = []string{"ws", "herdr-bots", "herdr-tools"}

// releaseCLIs are the programs every release has in bin/, as words for a shell.
const releaseCLIs = "ws herdr-agents herdr-bots herdr-tools rg"

// SumsFile is the SHA256SUMS a release was checked against, kept in its
// folder: herdr-tools install -on checks other machines' archives with it.
const SumsFile = "SHA256SUMS"
