package main

import (
	"slices"
	"strings"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/daemon"
)

var errProject = bot.ArgumentError("a project folder has only chats")

// A folder's chats have no memory, automations, items, channels or file history.
func projectCommand(cmd string) bool {
	name, sub, _ := strings.Cut(cmd, " ")
	return slices.Contains([]string{"chat", "chats", "send", "stop", "answer", "queue", "show", "project"}, name) && sub != "main"
}

// project opens the owner's own chat with an agent in a folder, without a bot.
func (c *cli) project(args []string) error {
	if len(args) == 0 || args[0] != "open" && args[0] != "set" {
		return bot.ArgumentError("expected project open or project set")
	}
	c.cmd += " " + args[0]
	fs := c.flags()
	if args[0] == "set" {
		permissions := fs.String("permissions", "", "ask (the agent's own settings) or full")
		b, err := c.load(fs, args[1:], 0)
		if err != nil {
			return err
		}
		b, err = b.SetPermissions(bot.Permissions(*permissions))
		if err != nil {
			return err
		}
		c.wake()
		return c.output(map[string]string{"bot": b.ID, "permissions": string(b.Permissions)}, nil, string(b.Permissions))
	}
	dir := fs.String("dir", "", "project folder")
	conversation := fs.String("conversation", "", "chat UUID; the same one returns the same chat")
	var profile agent.Profile
	fs.StringVar(&profile.Agent, "agent", "", "agent of a new chat")
	if err := c.parse(fs, args[1:], 0); err != nil {
		return err
	}
	if *conversation == "" {
		*conversation = bot.UUID()
	}
	if *dir == "" || !uuid.MatchString(*conversation) {
		return bot.ArgumentError("project open needs -dir DIR, -agent KEY and a UUID in -conversation")
	}
	b, err := daemon.OpenProject(c.ctx, c.root, *dir, *conversation, profile)
	if err != nil {
		return err
	}
	c.wake()
	return c.output(map[string]string{"bot": b.ID, "conversation": *conversation, "name": b.Name, "project": b.Project}, nil, b.ID+"\t"+*conversation)
}
