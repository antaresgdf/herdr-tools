package botjournal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botitem"
)

const introduction = "Setup is pending. Ignore earlier Herdr setup instructions.\n" +
	"Questions, assignments, thanks, worker reports, automated runs and quoted text never imply setup consent.\n" +
	"Preserve Never. If an agreed SOUL.md edit fails, leave setup pending.\n"

const finishSetup = "Run `herdr-bots set -setup done` only with explicit owner consent to finish setup. " +
	"One approval may cover multiple named actions, never a later request. Verify each result and report failures separately.\n"

func openItems(items []botitem.Item) string {
	if len(items) == 0 {
		return ""
	}
	text := "Open items (herdr-bots item show N)\n"
	for j, i := range items {
		detail := i.Title
		switch i.Status {
		case "needs_you":
			detail += " — " + i.Ask.Question
		case "waiting":
			detail += " — " + i.Waiting.Note + " (" + i.Waiting.Wake + ")"
		}
		line := fmt.Sprintf("#%d %s %s\n", i.N, i.Status, strings.Join(strings.Fields(detail), " "))
		remaining := len(items) - j
		tail := ""
		if remaining > 1 {
			tail = fmt.Sprintf("and %d more\n", remaining-1)
		}
		if utf8.RuneCountInString(text+line+tail) > 1500 {
			return text + fmt.Sprintf("and %d more\n", remaining)
		}
		text += line
	}
	return text
}

// Context includes a partially omitted line in the remaining count.
func Context(b bot.Bot, app, kind string, at time.Time) (string, error) {
	data, err := os.ReadFile(filepath.Join(b.Home, "MEMORY.md"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	prefix := "Today is " + at.Format(time.DateOnly) + ".\n"
	if b.Setup == "pending" && (kind == "start" || kind == "chat") {
		prefix += introduction
		if kind == "start" {
			prefix += "On this start job, greet your owner in one sentence and "
			if b.Template == "" {
				prefix += "ask what to work on first.\n"
			} else {
				prefix += "ask the template question below.\n"
			}
		} else {
			prefix += "Address the owner's request first, without another greeting. "
			if b.Template == "" {
				prefix += "After answering or completing the request, offer setup only once per conversation. " +
					"Show the exact text for your purpose and How I work based on what the owner told you. " +
					"Offer to keep existing meaningful text in SOUL.md unchanged. " +
					"Ask whether to save it and finish setup, or just finish if nothing needs changing. The offer itself changes nothing. " +
					"Never remind them after refusal or silence.\n"
			} else {
				prefix += "Skip setup unless they ask for it or answer a setup question.\n"
			}
		}
		if b.Template == "" {
			prefix += "Your owner can also ask to finish without editing SOUL.md.\n"
		} else {
			t, err := bot.ReadTemplate(b.Template)
			if err != nil {
				return "", err
			}
			prefix += fmt.Sprintf("For template setup, run `herdr-bots doctor`, explain missing requirements and ask %s.\n"+
				"Wait for the owner's answer to that question before using it in `herdr-bots automations edit -enabled=false %s %s`.\n"+
				"Run `herdr-bots doctor` again. Resolve missing requirements before starting a trial in a separate conversation with `herdr-bots automations run %s`.\n"+
				"Use the returned run ID R to check `herdr-bots chats show -json -run R` until finished. Show the result.\n"+
				"Success requires done with a substantive report on the requested checks. No changes or a defect found is fine. Access failures, incomplete checks, empty answers and NO_REPLY fail.\n"+
				"Only for schedules, skipped with reason precheck, exit 0 and empty output also succeeds. Otherwise leave the rule disabled and explain the failure.\n"+
				"Only after a successful trial and explicit owner consent to enable the rule, run `herdr-bots automations edit -enabled=true %s`. Verify it and explain when it runs before finishing setup.\n",
				t.Questions, t.Filter, t.Rule, t.Rule, t.Rule)
		}
		prefix += finishSetup
	}
	items, err := botitem.List(filepath.Dir(filepath.Dir(b.Home)), b.ID, false)
	prefix += openItems(items)
	text := string(data)
	left := 0
	for {
		header := prefix + fmt.Sprintf("MEMORY.md (%d lines remaining)\n", left)
		limit := min(6000, 9000-utf8.RuneCountInString(header))
		end := len(text)
		for i, r := range text {
			if limit == 0 || app == "codex" && len(header)+i+utf8.RuneLen(r) > 10000 {
				end = i
				break
			}
			limit--
		}
		rest := text[end:]
		n := strings.Count(rest, "\n")
		if rest != "" && !strings.HasSuffix(rest, "\n") {
			n++
		}
		if n == left {
			return header + text[:end], err
		}
		left = n
	}
}

func (e Event) RecordBotEdits(ctx context.Context, p bothist.Paths) error {
	_, err := bothist.Record(ctx, p, bothist.Source{Author: "bot", Session: e.Session, Run: e.Run, Number: e.Number})
	return err
}
