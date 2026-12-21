package bot

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"herdr-tools/ws/internal/botrun/records"
)

//go:embed templates/*
var files embed.FS

func (b Bot) render(file, source string, data any) (bool, error) {
	t, err := template.ParseFS(files, "templates/"+source)
	if err != nil {
		return false, err
	}
	var out bytes.Buffer
	if err := t.Execute(&out, data); err != nil {
		return false, err
	}
	path := filepath.Join(b.Home, file)
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if bytes.Equal(old, out.Bytes()) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	err = records.Replace(path, out.Bytes())
	return err == nil, err
}

func (b Bot) checkPaths(names ...string) error {
	root, err := os.OpenRoot(b.Home)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range names {
		if _, err := root.Stat(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("cannot prepare bot home: %w", err)
		}
	}
	return nil
}

func (b Bot) memory() error {
	if err := os.MkdirAll(filepath.Join(b.Home, "memory"), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(b.Home, "MEMORY.md"), os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

func (b Bot) PrepareChat() error {
	return b.Locked(func(current Bot) error {
		if !current.Trusted() {
			return ErrTrust
		}
		if current.Project != "" {
			return nil
		}
		if _, err := current.GeneratedHooks(true); err != nil {
			return err
		}
		return current.instructions()
	})
}

// WriteSkills installs the built-in skills in a home or a tidy-up copy.
func WriteSkills(home string) error {
	var b Bot
	b.Home = home
	skills := map[string]string{
		"skills/herdr-memory/SKILL.md":  "herdr-memory.md",
		"skills/herdr-skills/SKILL.md":  "herdr-skills.md",
		"skills/herdr-items/SKILL.md":   "herdr-items.md",
		"skills/herdr-workers/SKILL.md": "herdr-workers.md",
	}
	paths := []string{".claude/skills", ".agents/skills"}
	for file := range skills {
		for _, dir := range []string{"skills", filepath.Dir(file)} {
			path := filepath.Join(home, dir)
			if info, err := os.Lstat(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			} else if info != nil && info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("cannot install built-in skill through symlink %s", path)
			}
		}
		paths = append(paths, file)
	}
	if err := b.checkPaths(paths...); err != nil {
		return err
	}
	for file, source := range skills {
		if _, err := b.render(file, source, b); err != nil {
			return err
		}
	}
	for _, dir := range []string{".claude", ".agents"} {
		path := filepath.Join(b.Home, dir, "skills")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if target, err := os.Readlink(path); err == nil {
			if target == "../skills" {
				continue
			}
			if err := os.Remove(path); err != nil {
				return err
			}
		}
		if err := os.Symlink("../skills", path); err != nil {
			return err
		}
	}
	return nil
}

func (b Bot) instructions() error {
	if err := b.checkPaths("MEMORY.md", "AGENTS.md", "CLAUDE.md"); err != nil {
		return err
	}
	if err := WriteSkills(b.Home); err != nil {
		return err
	}
	if err := b.memory(); err != nil {
		return err
	}
	for file, source := range map[string]string{
		"AGENTS.md": "AGENTS.md", "CLAUDE.md": "CLAUDE.md",
	} {
		if _, err := b.render(file, source, b); err != nil {
			return err
		}
	}
	return nil
}

// Match the complete generated files, leaving project hooks untouched.
func (b Bot) GeneratedHooks(remove bool) (matched []string, err error) {
	if remove && !b.Trusted() {
		return nil, ErrTrust
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return matched, err
	}
	link := "'" + strings.ReplaceAll(filepath.Join(home, ".local/bin/herdr-bots"), "'", "'\\''") + "'"
	root, err := os.OpenRoot(b.Home)
	if err != nil {
		return matched, err
	}
	defer root.Close()
	for _, app := range []string{"codex", "claude"} {
		dir := "." + app
		name := "hooks.json"
		if app == "claude" {
			name = "settings.json"
		}
		info, err := root.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) || err == nil && !info.IsDir() {
			continue
		}
		if err != nil {
			return matched, err
		}
		path := filepath.Join(dir, name)
		info, err = root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
			continue
		}
		if err != nil {
			return matched, err
		}
		raw, err := root.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return matched, err
		}
		cmd, _ := json.Marshal(link + " hook " + app)
		hooks := fmt.Sprintf(`[{"type":"command","command":%s,"timeout":2}]`, cmd)
		entry := `[{"hooks":` + hooks + `}]`
		var memory, failure string
		if app == "claude" {
			memory = "\"autoMemoryEnabled\": false,\n  "
			failure = `"StopFailure": [{"matcher":"rate_limit","hooks":` + hooks + "}],\n    "
		}
		generated := fmt.Sprintf(`{
  %s"hooks": {
    "SessionStart": %s,
    "UserPromptSubmit": %s,
    "Stop": %s,
    %s"SessionEnd": %s
  }
}
`, memory, entry, entry, entry, failure, entry)
		if string(raw) == generated {
			if remove {
				if err := root.Remove(path); err != nil {
					return matched, err
				}
			}
			matched = append(matched, path)
		}
	}
	return matched, nil
}
