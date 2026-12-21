package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"time"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/pathx"
)

// Permissions say whether the agents of a project folder ask before they act.
type Permissions string

const (
	Ask  Permissions = "ask" // as in a terminal, by the agent's own settings
	Full Permissions = "full"
)

// Dir is where the agent works. A project's chats run in its folder, while
// their files stay in the private home.
func (b Bot) Dir() string {
	if b.Project != "" {
		return b.Project
	}
	return b.Home
}

// Asks reports whether the agent needs the owner's consent for its actions.
func (b Bot) Asks() bool { return b.Project != "" && b.Permissions != Full }

func projectSlug(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return "p-" + hex.EncodeToString(sum[:8])
}

// OpenProject returns the owner of a folder's chats and creates it when the
// folder has none. It never writes into the folder.
func OpenProject(ctx context.Context, root, dir string, profile agent.Profile) (Bot, error) {
	if err := profile.Require(agent.Bot); err != nil {
		return Bot{}, ArgumentError(err.Error())
	}
	if !filepath.IsAbs(dir) {
		return Bot{}, ArgumentError("expected an absolute project folder")
	}
	dir, err := pathx.Canonical(dir)
	if err != nil {
		return Bot{}, err
	}
	if info, err := os.Stat(dir); err != nil {
		return Bot{}, err
	} else if !info.IsDir() {
		return Bot{}, ArgumentError("expected a folder: " + dir)
	}
	slug := projectSlug(dir)
	b, err := Load(root, slug)
	if errors.Is(err, os.ErrNotExist) {
		b = Bot{Info: Info{ID: UUID(), Slug: slug, Name: filepath.Base(dir), Agent: profile, Setup: "done", Project: dir, Permissions: Ask}}
		b, err = b.create(ctx, root, "", Template{}, NoLaunch)
		if errors.Is(err, os.ErrExist) { // Another window was first.
			b, err = Load(root, slug)
		}
	}
	if err != nil {
		return Bot{}, err
	}
	if b.Project != dir {
		return Bot{}, errors.New("bot " + slug + " takes the place of this folder's chats")
	}
	return b, b.touch()
}

func (b Bot) openedPath() string { return filepath.Join(b.State, "opened") }

func (b Bot) touch() error {
	return os.WriteFile(b.openedPath(), nil, 0o600)
}

// OpenedAt is when a window last showed a chat of this folder.
func (b Bot) OpenedAt() time.Time {
	info, err := os.Stat(b.openedPath())
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

// SetPermissions changes how the next turns in a project folder run.
func (b Bot) SetPermissions(p Permissions) (Bot, error) {
	if b.Project == "" || p != Ask && p != Full {
		return Bot{}, ArgumentError("expected a project folder and permissions ask or full")
	}
	err := b.Locked(func(current Bot) error {
		b = current
		b.Permissions = p
		return b.save()
	})
	return b, err
}
