package bot

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"herdr-tools/ws/internal/agent"
)

func TestOpenProject(t *testing.T) {
	root, dir := t.TempDir(), filepath.Join(t.TempDir(), "My app")
	profile := agent.Profile{Agent: "claude"}
	if _, err := OpenProject(t.Context(), root, dir, profile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := OpenProject(t.Context(), root, dir, profile)
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "My app" || b.Dir() != b.Project || !b.Asks() || b.Trusted() || time.Since(b.OpenedAt()) > time.Minute {
		t.Fatalf("%+v", b)
	}
	// The folder stays as it was, and the home has no bot's files.
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
	files, err := os.ReadDir(b.Home)
	for _, f := range files {
		if name := f.Name(); name != "bot.json" && name != "automations.json" && name != ".lock" {
			t.Error(name)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := b.PrepareChat(); !errors.Is(err, ErrTrust) {
		t.Fatal(err)
	}
	if b, err = b.ConfirmTrust(); err != nil || !b.Trusted() || b.Trust.Home != b.Project {
		t.Fatal(b.Trust, err)
	}
	if err := b.PrepareChat(); err != nil {
		t.Fatal(err)
	}
	if _, err = b.SetPermissions("some"); err == nil {
		t.Fatal("took unknown permissions")
	}
	if b, err = b.SetPermissions(Full); err != nil || b.Asks() {
		t.Fatal(b, err)
	}
	// The same folder through a link is the same project, whatever the agent.
	link := filepath.Join(root, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	again, err := OpenProject(t.Context(), root, link, agent.Profile{Agent: "codex"})
	if err != nil || again.ID != b.ID || !again.Trusted() || again.Permissions != Full {
		t.Fatal(again, err)
	}
	if plain := create(t, root); plain.Dir() != plain.Home || plain.Asks() {
		t.Fatal(plain)
	}
	if _, err := create(t, t.TempDir()).SetPermissions(Ask); err == nil {
		t.Fatal("a bot always has full permissions")
	}
}
