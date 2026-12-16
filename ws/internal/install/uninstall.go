package install

import (
	"context"
	"fmt"
	"io"
	"os"
)

// Uninstall takes away what the state says herdr-tools put here: its links
// in BinDir (the CLIs, and git where it linked one), its PATH lines in the
// profile file, the data folder and the daemon's state. The mods, layout and
// keys came in through Herdr's gallery and go the same way: deleting them.
// stop stops the language-server daemons first; nil stops every release's
// (StopAllDaemons with stopOne).
func Uninstall(ctx context.Context, p Paths, out io.Writer, stop func(context.Context) error) error {
	unlock, err := lock(p)
	if err != nil {
		return err
	}
	defer unlock()
	st, err := ReadState(p)
	if err != nil {
		return err
	}
	if st.Version == "" {
		return fmt.Errorf("herdr-tools is not installed in %s", p.Data)
	}
	if stop == nil {
		stop = func(ctx context.Context) error { return StopAllDaemons(ctx, p, stopOne, out) }
	}
	if err := stop(ctx); err != nil {
		return fmt.Errorf("stop the language-server daemon: %w", err)
	}
	releaseBots, err := stopBots(ctx, p)
	if err != nil {
		return fmt.Errorf("stop the Bots daemon: %w", err)
	}
	defer releaseBots()
	for _, link := range st.Links {
		if _, err := os.Lstat(link); err != nil {
			continue
		}
		if !p.ours(link) {
			_, _ = fmt.Fprintf(out, "kept %s (points elsewhere now)\n", link)
			continue
		}
		if err := os.Remove(link); err != nil {
			return err
		}
	}
	if st.Profile != "" {
		if err := removeProfileBlock(st.Profile); err != nil {
			return err
		}
	}
	for _, dir := range []string{p.Data, p.State} {
		if dir == "" {
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	_ = os.Remove(p.writesLockPath())
	_ = os.Remove(p.lockPath()) // ours, held until this returns; flock does not need the name
	_, _ = fmt.Fprintf(out, "herdr-tools %s removed. Its mods and layout stay in Herdr: delete them there, after switching layouts (ctrl-shift-l).\n", st.Version)
	_, _ = fmt.Fprintf(out, "Bot data stays in %s. Bot chats and other bot terminals stay open.\n", BotsDir(p.Home))
	return nil
}

// RemoveVersion removes one release that is not in use, and the LSP packages
// only it named. Another computer's mods may run it on this machine: they
// install it again when they need it.
func RemoveVersion(p Paths, version string, out io.Writer) error {
	unlock, err := lock(p)
	if err != nil {
		return err
	}
	defer unlock()
	st, err := ReadState(p)
	if err != nil {
		return err
	}
	if !plainName(version) {
		return fmt.Errorf("%q is not a release version", version)
	}
	dir := p.version(version)
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("herdr-tools %s is not installed in %s", version, p.versions())
	}
	// Compared as folders, not by name: a file system may take 1.0.0-rc1 for
	// 1.0.0-RC1, and after an install cut short current is not the state's.
	same := func(path string) bool {
		other, err := os.Stat(path)
		return err == nil && os.SameFile(info, other)
	}
	if same(p.version(st.Version)) || same(p.Current()) {
		return fmt.Errorf("herdr-tools %s is in use: uninstall removes it with the rest", version)
	}
	wasPrevious := st.Previous != "" && same(p.version(st.Previous))
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if wasPrevious {
		st.Previous = ""
		if err := writeState(p, st); err != nil {
			return err
		}
	}
	// Only this release goes: the LSP packages no remaining release names go with it.
	entries, err := os.ReadDir(p.versions())
	if err != nil {
		return err
	}
	var keep []string
	for _, e := range entries {
		keep = append(keep, e.Name())
	}
	if err := pruneLSP(p, keep...); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "removed herdr-tools %s from %s\n", version, p.versions())
	return nil
}
