package bot

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"herdr-tools/ws/internal/keychain"
	"herdr-tools/ws/internal/source/telegram"
)

type Telegram struct {
	Binding   string    `json:"binding"`
	Since     time.Time `json:"since"`
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Owner     int64     `json:"owner,omitempty"`
	OwnerName string    `json:"ownerName,omitempty"`
	Chat      int64     `json:"chat,omitempty"`
	Tidy      bool      `json:"tidy"`
}

// Existing connections keep the earliest binding, with slug breaking ties.
func (b Bot) CheckTelegram(id int64) error {
	bots, err := List(filepath.Dir(filepath.Dir(b.Home)))
	for _, other := range bots {
		t := other.Telegram
		if t.Binding == "" || t.ID != id || other.ID == b.ID {
			continue
		}
		if b.Telegram.Binding == "" || cmp.Or(t.Since.Compare(b.Telegram.Since), strings.Compare(other.Slug, b.Slug)) < 0 {
			return ArgumentError(fmt.Sprintf("Telegram bot already connected to %s (%s)", other.Name, other.Slug))
		}
	}
	if b.Telegram.Binding == "" || bots == nil {
		return err
	}
	return nil
}

func (b Bot) ConnectTelegram(ctx context.Context, token string, me telegram.User) error {
	return b.Locked(func(current Bot) error {
		if current.Telegram.Binding != "" {
			return ArgumentError("disconnect Telegram first")
		}
		homes, err := b.lockHomes(ctx)
		if err != nil {
			return err
		}
		defer homes.Close()
		if err := current.CheckTelegram(me.ID); err != nil {
			return err
		}
		// Removal must find the Keychain account even if connect stops before save.
		if keychain.Storage() == "keychain" {
			if err := os.WriteFile(filepath.Join(b.State, "telegram.keychain"), nil, 0600); err != nil {
				return err
			}
		}
		if err := keychain.Write(ctx, b.State, token); err != nil {
			return err
		}
		current.Telegram = Telegram{Binding: UUID(), Since: time.Now(), ID: me.ID, Name: me.Username}
		if err := current.save(); err != nil {
			return errors.Join(err, keychain.Delete(context.WithoutCancel(ctx), b.State))
		}
		return nil
	})
}

func (b Bot) ConfirmTelegram(shown telegram.Request) error {
	return b.Locked(func(current Bot) error {
		t := &current.Telegram
		if t.Binding == "" || t.Binding != b.Telegram.Binding || t.Owner != 0 {
			return ArgumentError("no pending Telegram connection")
		}
		data, err := os.ReadFile(filepath.Join(b.State, "state.json"))
		if err != nil {
			return err
		}
		var state struct{ Telegram telegram.State }
		if err := json.Unmarshal(data, &state); err != nil {
			return err
		}
		if s := state.Telegram; s.Binding != t.Binding || s.Request != shown {
			return ArgumentError("the Telegram request has changed")
		}
		t.Owner, t.Chat, t.OwnerName, t.Since = shown.User, shown.Chat, shown.Name, time.Now()
		return current.save()
	})
}

func (b Bot) DisconnectTelegram(ctx context.Context) error {
	return b.Locked(func(current Bot) error {
		if current.Telegram.Binding != b.Telegram.Binding {
			return ArgumentError("the Telegram connection has changed")
		}
		return current.disconnect(ctx)
	})
}

func (b Bot) disconnect(ctx context.Context) error {
	state := b.State
	marker := filepath.Join(state, "telegram.keychain")
	if keychain.Storage() == "keychain" {
		if b.Telegram.Binding == "" {
			if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
				return nil
			} else if err != nil {
				return err
			}
		}
		// Keychain does not distinguish a missing token from a failed delete.
		state = strings.TrimSuffix(state, ".removed")
		if err := keychain.Write(ctx, state, "-"); err != nil {
			return err
		}
	}
	if err := keychain.Delete(ctx, state); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if keychain.Storage() == "keychain" {
		if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if b.Telegram.Binding == "" {
		return nil
	}
	b.Telegram = Telegram{}
	return b.save()
}
