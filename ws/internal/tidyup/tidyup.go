package tidyup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"herdr-tools/ws/internal/agent"
	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/bothist"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/botrun/records"
)

const prompt = `Read the herdr-memory skill and follow it. Read {{.InputPath}}, the memory files and the archive.
Tidy the memory files in this copy using the owner's turns, the run summary and the owner's undo history.
Leave the files alone if no change is justified. End with a short account of your edits.
`

const review = `Read the herdr-memory skill. Check the diff below against that skill and {{.InputPath}}.
Verify each fact about the owner against their own words. Verify each lesson about a run against
the run summary. Inspect removals and merges for lost details. Fix errors in this copy yourself.
If nothing should stand, restore the original files. Leave SOUL.md intact. Put any proposal for
the owner in soul, or use an empty string. Return JSON matching the schema.
{{.Diff}}
`

const schema = `{"type":"object","additionalProperties":false,"required":["verdict","summary","soul"],
 "properties":{"verdict":{"type":"string","enum":["keep","fixed","reverted"]},
 "summary":{"type":"string","maxLength":400},"soul":{"type":"string"}}}`

// Snapshot contains one bot's journal in file order and its runs, undos and cached limits.
type Snapshot struct {
	Bot     bot.Bot
	Run     string
	Number  int
	Limits  map[string]botrun.Limit
	Through Through
	Journal []Row
	Runs    []botrun.Run
	Undos   []Undo
}

type Review = records.Review
type Size = records.Size
type Result = records.Tidy

type State struct {
	Result
	LastSlot time.Time `json:"lastSlot,omitzero"`
	NextAt   time.Time `json:"nextAt,omitzero"`
}

// Save the cut and review before Apply. After a restart only Recover may finish the transfer.
type Draft struct {
	Result
	dir, base, writerDiff string
	paths                 bothist.Paths
	number                int
}

func (d Draft) finish(status, reason, id string) Result {
	d.At, d.Status, d.Reason, d.History = time.Now(), status, reason, id
	if status == "applied" || status == "unchanged" {
		d.Through = d.Cut
		d.Warning = d.After.Chars*10 < d.Before.Chars*7
	}
	d.Cut = Through{}
	return d.Result
}

func (d Draft) applied(ctx context.Context, paths bothist.Paths, id string) (Result, error) {
	before, err := bothist.MemoryAt(ctx, paths, id+"^")
	if err != nil {
		return Result{}, err
	}
	after, err := bothist.MemoryAt(ctx, paths, id)
	if err != nil {
		return Result{}, err
	}
	d.Before, d.After = size(before), size(after)
	return d.finish("applied", "", id), nil
}

func (d Draft) Recover(ctx context.Context, paths bothist.Paths) (Result, error) {
	log, err := bothist.List(ctx, paths, 0)
	if err != nil {
		return Result{}, err
	}
	for _, e := range log {
		if e.Author == "tidy-up" && e.Run == d.Run {
			return d.applied(ctx, paths, e.ID)
		}
	}
	return d.finish("failed", "interrupted before commit", ""), nil
}

func (d *Draft) Apply(ctx context.Context) (result Result, err error) {
	if d.Status != "" {
		return d.Result, nil
	}
	defer func() {
		if err == nil {
			d.Result = result
			d.Close()
		}
	}()
	if d.History == "" {
		d.History, err = bothist.Apply(ctx, d.paths, d.base, d.dir, bothist.Source{Author: "tidy-up", Run: d.Run, Number: d.number})
	}
	switch {
	case errors.As(err, new(*bothist.ConflictError)):
		return d.finish("conflict", err.Error(), ""), nil
	case err != nil:
		return Result{}, err
	case d.History != "":
		return d.applied(ctx, d.paths, d.History)
	}
	if d.Before, err = Measure(filepath.Join(d.paths.Home, "MEMORY.md")); err != nil {
		return Result{}, err
	}
	d.After = d.Before
	return d.finish("unchanged", "", ""), nil
}

func (d Draft) Close() { os.RemoveAll(d.dir) }

func (d *Draft) Fail(reason string) {
	d.Close()
	d.Result = d.finish("failed", reason, "")
}

// Prepare runs both passes without holding write.lock. A nonempty status is final.
func Prepare(ctx context.Context, s Snapshot) Draft {
	d := Draft{Result: Result{Run: s.Run, StartedAt: time.Now(), Through: s.Through}, paths: s.Bot.Paths, number: s.Number}
	input, cut := s.material()
	d.Cut = cut
	if input == "" {
		d.Result = d.finish("skipped", "nothing_new", "")
		return d
	}
	reviewer := s.Bot.Tidy.Review
	reset := d.StartedAt
	for _, app := range []string{s.Bot.Agent.Agent, reviewer.Agent} {
		limit := s.Limits[app]
		if limit.Note != "" && d.LimitNote != limit.Note {
			d.LimitNote = strings.TrimSpace(d.LimitNote + " " + limit.Note)
		}
		if limit.Reset.After(reset) {
			reset = limit.Reset
		}
	}
	if reset.After(d.StartedAt) {
		d.LimitNote = reset.Format(time.RFC3339Nano)
		d.Result = d.finish("skipped", "limit", "")
		return d
	}
	if err := d.passes(ctx, input, s.Bot.Agent, reviewer); err != nil {
		d.Fail(err.Error())
	}
	return d
}

func (d *Draft) passes(ctx context.Context, input string, writer, reviewer agent.Profile) error {
	root := filepath.Join(d.paths.State, "tidy")
	if err := os.Mkdir(root, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	copies, _ := fs.Glob(os.DirFS(root), "copy-*")
	for _, name := range copies {
		if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
			return err
		}
	}
	var err error
	if d.dir, err = os.MkdirTemp(root, "copy-"); err != nil {
		return err
	}
	if d.base, err = bothist.Checkout(ctx, d.paths, d.dir); err != nil {
		return err
	}
	if err := d.skills(); err != nil {
		return err
	}
	path := filepath.Join(d.dir, "input.txt")
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		return err
	}
	memory := filepath.Join(d.dir, "MEMORY.md")
	if d.Before, err = Measure(memory); err != nil {
		return err
	}
	if _, err := d.pass(ctx, writer, strings.ReplaceAll(prompt, "{{.InputPath}}", path), ""); err != nil {
		return fmt.Errorf("writer: %w", err)
	}
	d.writerDiff, err = bothist.DraftDiff(ctx, d.paths, d.base, d.dir)
	if err != nil {
		return err
	}
	answer, err := d.pass(ctx, reviewer, strings.NewReplacer("{{.InputPath}}", path, "{{.Diff}}", d.writerDiff).Replace(review), schema)
	if err != nil {
		return fmt.Errorf("reviewer: %w", err)
	}
	var fields map[string]*string
	if json.Unmarshal([]byte(answer), &fields) != nil || len(fields) != 3 || fields["verdict"] == nil || fields["soul"] == nil || fields["summary"] == nil || utf8.RuneCountInString(*fields["summary"]) > 400 {
		return errors.New("invalid reviewer answer")
	}
	switch *fields["verdict"] {
	case "keep", "fixed", "reverted":
		d.Review = Review{Verdict: *fields["verdict"], Summary: *fields["summary"], Soul: *fields["soul"]}
	default:
		return errors.New("invalid reviewer verdict")
	}
	d.After, err = Measure(memory)
	return err
}

func (d Draft) pass(ctx context.Context, p agent.Profile, text, shape string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	lock, err := bot.WorkLock(d.paths.State)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	return agent.Run(ctx, p, d.dir, text, []string{"HERDR_BOT_BG=tidy"}, shape)
}

func (d Draft) skills() error {
	if err := bot.WriteSkills(d.dir); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(d.dir, "skills/herdr-memory/SKILL.md"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString("Keep lessons from repeated failures only when confirmed by the run summary.\n")
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.MkdirAll(filepath.Join(d.dir, "memory"), 0o700)
}

func Measure(path string) (Size, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Size{}, nil
	}
	return size(string(data)), err
}

func size(data string) Size {
	n := strings.Count(data, "\n")
	if len(data) > 0 && data[len(data)-1] != '\n' {
		n++
	}
	return Size{Chars: utf8.RuneCountInString(data), Lines: n}
}
