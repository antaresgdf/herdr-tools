package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/daemon"
)

const trustHelp = "allow the bot to run commands with your full permissions"

func fromTool() bool {
	return os.Getenv("HERDR_BOT_BG") != "" || os.Getenv("HERDR_BOT_WORKER") != "" || os.Getenv("HERDR_BOT_WORK_ID") != "" || hasAttempt()
}

func hasAttempt() bool {
	return os.Getenv("HERDR_BOT_ID") != "" ||
		os.Getenv("HERDR_CONVERSATION_ID") != "" || os.Getenv("HERDR_RUN_ID") != "" || os.Getenv("HERDR_ATTEMPT") != ""
}

// Enqueue is the receipt. Serve also checks the queue on its next poll.
func (c *cli) wake() { _ = daemon.Wake(c.ctx, c.root) }

func (c *cli) chat(args []string) error {
	fs := c.flags()
	trust := fs.Bool("trust", false, trustHelp)
	b, err := c.load(fs, args, 0)
	if err != nil {
		return err
	}
	if *trust {
		if _, err = b.ConfirmTrust(); err != nil {
			return err
		}
	}
	wake := daemon.Wake(c.ctx, c.root)
	deadline := time.Now().Add(5 * time.Second)
	for {
		s, _, err := c.snapshot()
		if err != nil && !errors.Is(err, errStopped) {
			return err
		}
		if wake != nil {
			return errStopped
		}
		if id := s.bot(b.ID).MainConversation; err == nil && id != "" {
			return c.output(map[string]string{"bot": b.ID, "conversation": id}, nil, id)
		}
		if time.Now().After(deadline) {
			return errStopped
		}
		select {
		case <-c.ctx.Done():
			return c.ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (c *cli) control(args []string) error {
	fs := c.flags()
	var a botrun.Address
	fs.StringVar(&a.Conversation, "conversation", "", "conversation ID")
	fs.StringVar(&a.Run, "run", "", "run ID")
	fs.IntVar(&a.Attempt, "attempt", 0, "active attempt number")
	var question, answers, path string
	if c.cmd == "answer" {
		fs.StringVar(&question, "question", "", "question ID")
		fs.StringVar(&answers, "answers", "", "JSON object of answer arrays by field ID")
		fs.StringVar(&path, "answers-file", "", "private JSON file for secret answers")
	}
	b, err := c.load(fs, args, 0)
	if err != nil {
		return err
	}
	if a.Conversation == "" || a.Run == "" || a.Attempt < 1 {
		return bot.ArgumentError("expected -conversation ID -run ID -attempt N")
	}
	a.Bot = b.ID
	if c.cmd == "stop" {
		err = daemon.Stop(c.ctx, c.root, a)
	} else {
		if question == "" || (answers == "") == (path == "") {
			return bot.ArgumentError("answer needs -question and exactly one of -answers or -answers-file")
		}
		data := []byte(answers)
		if path != "" {
			data, err = os.ReadFile(path)
			if err != nil {
				return bot.ArgumentError("cannot read -answers-file: " + err.Error())
			}
		}
		var values map[string][]string
		if json.Unmarshal(data, &values) != nil || len(values) == 0 {
			return bot.ArgumentError("expected a JSON object of answer arrays by field ID")
		}
		err = daemon.Answer(c.ctx, c.root, a, question, values)
	}
	return c.output(map[string]bool{"ok": true}, err, "OK")
}

func (c *cli) page(b bot.Bot, q botjournal.PageRequest) error {
	all := q.View == "" && q.Limit == 0 && q.Before == "" && q.After == "" && q.Through == ""
	if all {
		q.Limit = math.MaxInt
		q.After = (botjournal.Position{}).Cursor(b.ID, q.Conversation)
	}
	p, err := botjournal.ReadPage(b, q)
	if err != nil {
		return err
	}
	for all && p.HasMore {
		q.After, q.Through = p.Next, p.Through
		next, err := botjournal.ReadPage(b, q)
		if err != nil {
			return err
		}
		p.Events = append(p.Events, next.Events...)
		p.Next, p.HasMore = next.Next, next.HasMore
	}
	if c.asJSON {
		return c.output(p, nil)
	}
	var fragment strings.Builder
	for _, entry := range p.Events {
		e := entry.Event
		if e == nil {
			if !all {
				if _, err := fmt.Fprintln(c.stdout, entry.Fragment); err != nil {
					return err
				}
				continue
			}
			fragment.WriteString(entry.Fragment)
			if !entry.Last {
				continue
			}
			if err := json.Unmarshal([]byte(fragment.String()), &e); err != nil {
				return err
			}
			fragment.Reset()
		}
		value := e.Reason
		if e.Text != nil {
			value = *e.Text
		}
		if _, err := fmt.Fprintln(c.stdout, e.Event+"\t"+value); err != nil {
			return err
		}
	}
	return nil
}
