package install

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"herdr-tools/ws/internal/agent"
)

// Check is one finding of Doctor.
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// Doctor checks the release this run is of (Paths.InUse: doctor -on runs the
// one the mods here use there): its CLIs, the API they offer and its LSP
// packages; and what the releases share: current, git, the links and the login PATH.
func Doctor(ctx context.Context, p Paths) []Check {
	var out []Check
	add := func(name string, ok bool, format string, args ...any) {
		out = append(out, Check{Name: name, OK: ok, Detail: fmt.Sprintf(format, args...)})
	}
	st, err := ReadState(p)
	if err != nil {
		add("state", false, "%v", err)
		return out
	}
	// current broken does not stop the checks of a release run by its version.
	cur, err := currentRelease(p)
	switch {
	case err != nil:
		add("current", false, "%v", err)
		if p.Running == "" {
			return out
		}
	case cur.Version != st.Version:
		add("current", false, "%s, but the last install recorded %s", cur.Version, st.Version)
	default:
		add("current", true, "%s in %s", cur.Version, p.Data)
	}
	rel, err := runningRelease(p)
	if err != nil {
		add("release", false, "%v", err)
		return out
	}
	add("release", true, "%s in %s", rel.Version, p.InUse())

	for _, cli := range []struct{ name, args string }{{"ws", "version -json"}, {"herdr-agents", "version"}, {"herdr-bots", "version"}} {
		bin := filepath.Join(p.InUse(), "bin", cli.name)
		raw, err := exec.CommandContext(ctx, bin, strings.Fields(cli.args)...).Output()
		var info struct {
			Version string `json:"version"`
			API     int    `json:"api"`
		}
		if err == nil {
			err = json.Unmarshal(raw, &info)
		}
		switch {
		case err != nil:
			add(cli.name, false, "%s: %v", bin, err)
		case info.API != rel.API || info.Version != rel.Version:
			add(cli.name, false, "%s api %d, release %s api %d", info.Version, info.API, rel.Version, rel.API)
		default:
			add(cli.name, true, "%s api %d", info.Version, info.API)
		}
	}
	rg := filepath.Join(p.InUse(), "bin", "rg")
	if raw, err := exec.CommandContext(ctx, rg, "--version").Output(); err != nil {
		add("rg", false, "%s: %v", rg, err)
	} else {
		add("rg", true, "%s", strings.SplitN(string(raw), "\n", 2)[0])
	}

	switch git, err := exec.LookPath("git"); {
	case err != nil && runtime.GOOS == "linux":
		add("git", false, "no git on PATH: install it with the system's package manager (apt install git, dnf install git, apk add git)")
	case err != nil:
		add("git", false, "no git on PATH: install git, or install herdr-tools again (it brings git to a Mac without one)")
	case p.ours(git):
		add("git", true, "%s: the git of herdr-tools", git)
	default:
		add("git", true, "%s", git)
	}
	for _, link := range st.Links {
		target, err := os.Readlink(link)
		ok := err == nil && strings.HasPrefix(target, p.Data+string(filepath.Separator))
		if _, statErr := os.Stat(link); statErr != nil {
			ok = false
		}
		add("link "+filepath.Base(link), ok, "%s -> %s", link, target)
	}
	if login, err := ReadLogin(ctx); err != nil {
		add("login PATH", false, "%v", err)
	} else if login.Path != "" {
		if indexOf(filepath.SplitList(login.Path), p.BinDir) >= 0 {
			add("login PATH", true, "has %s", p.BinDir)
		} else {
			add("login PATH", false, "lacks %s: install herdr-tools again, or add it to your shell's profile", p.BinDir)
		}
	}
	if runtime.GOOS == "linux" {
		if musl, _ := filepath.Glob("/lib/ld-musl-*"); len(musl) > 0 {
			add("libc", true, "musl (%s): the CLIs work; Node, the language servers and the diagram renderer need glibc and do not", musl[0])
		}
	}
	pkgs, err := ListPackages(p)
	if err != nil {
		add("lsp", false, "%v", err)
	} else {
		var have, missing []string
		for _, pk := range pkgs {
			if pk.Installed {
				have = append(have, pk.Name)
			} else {
				missing = append(missing, pk.Name)
			}
		}
		add("lsp", true, "installed: %s; on demand: %s", listOrNone(have), listOrNone(missing))
	}
	for _, pr := range agent.Probes(ctx) {
		switch {
		case !pr.Installed:
			add("agent "+pr.Key, true, "not installed")
		case pr.Err != nil:
			add("agent "+pr.Key, false, "%v", pr.Err)
		case len(pr.Missing) > 0:
			add("agent "+pr.Key, false, "its help lacks %s: calls using these flags may fail", strings.Join(pr.Missing, ", "))
		default:
			add("agent "+pr.Key, true, "knows the flags used by ws and herdr-bots")
		}
	}
	return out
}

func listOrNone(list []string) string {
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(list, ", ")
}

// Healthy reports whether every check passed.
func Healthy(checks []Check) bool {
	for _, c := range checks {
		if !c.OK {
			return false
		}
	}
	return true
}
