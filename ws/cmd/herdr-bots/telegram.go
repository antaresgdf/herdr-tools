package main

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/source/telegram"
)

func (c *cli) telegram(args []string) error {
	if len(args) == 0 || args[0] != "telegram" {
		return bot.ArgumentError("expected telegram")
	}
	c.cmd += " telegram"
	fs := c.flags()
	var owner *string
	if c.cmd == "connect telegram" {
		fs.Func("owner", "confirm the Telegram user ID shown in Channels", func(s string) error { owner = &s; return nil })
	}
	b, err := c.load(fs, args[1:], 0)
	if err != nil {
		return err
	}
	ok := map[string]bool{"ok": true}
	if c.cmd == "disconnect telegram" {
		b.ExpectedBinding = c.binding
		return c.output(ok, b.DisconnectTelegram(c.ctx), "Telegram disconnected")
	}
	if owner != nil {
		s, _, err := c.snapshot()
		if err != nil {
			return err
		}
		shown := s.bot(b.ID).Telegram
		if shown.Binding != b.Telegram.Binding || shown.Request.User == 0 || strconv.FormatInt(shown.Request.User, 10) != *owner {
			return bot.ArgumentError("expected the Telegram user ID shown in Channels")
		}
		return c.output(ok, b.ConfirmTelegram(shown.Request), "Telegram owner confirmed")
	}
	if b.Telegram.Binding != "" {
		return bot.ArgumentError("disconnect Telegram first")
	}
	token, err := c.readToken()
	if err != nil {
		return err
	}
	me, err := telegram.New(token).GetMe(c.ctx)
	if err != nil {
		return err
	}
	return c.output(ok, b.ConnectTelegram(c.ctx, token, me), "Send /start to @"+me.Username+" in a private chat, then confirm your ID in Channels.")
}

func (c *cli) readToken() (token string, err error) {
	stty := func(arg string) ([]byte, error) {
		cmd := exec.Command("/bin/stty", arg)
		cmd.Stdin = c.stdin
		return cmd.Output()
	}
	mode, err := stty("-g")
	if err != nil {
		return "", errors.New("enter the Telegram token in a terminal")
	}
	if _, err = stty("-echo"); err != nil {
		return "", err
	}
	defer func() {
		_, restore := stty(strings.TrimSpace(string(mode)))
		err = errors.Join(err, restore)
	}()
	if !c.asJSON {
		fmt.Fprint(c.stderr, "Telegram token: ")
		defer fmt.Fprintln(c.stderr)
	}
	cmd := exec.CommandContext(c.ctx, "/usr/bin/head", "-n", "1")
	cmd.Stdin = c.stdin
	line, err := cmd.Output()
	token = strings.TrimSpace(string(line))
	if err != nil || token == "" {
		return "", errors.New("no Telegram token received")
	}
	return token, nil
}
