package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"herdr-tools/ws/internal/hcx"
)

// core answers terminal.list and get with terminals and records the labels set.
func core(t *testing.T, labels *[]string, terminals ...string) hcx.Client {
	t.Helper()
	gets := 0
	return hcx.Client{Run: func(_ context.Context, _ io.Reader, read func(io.Reader) error, args ...string) error {
		switch args[0] {
		case "connect":
			return read(strings.NewReader(`{"result":{"terminals":[` + strings.Join(terminals, ",") + `]}}`))
		case "get":
			gets++
			return read(strings.NewReader(terminals[min(gets, len(terminals))-1]))
		case "label":
			*labels = append(*labels, strings.Join(args[1:], " "))
			return read(strings.NewReader(`{}`))
		}
		t.Fatalf("hc %q", args)
		return nil
	}}
}

func put(t *testing.T, path string, at time.Time, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// child starts a program in a process session of its own and returns its PID.
func child(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd.Process.Pid
}

func mockThreads(t *testing.T, page func(map[string]any) (string, error)) {
	t.Helper()
	old := codexServer
	t.Cleanup(func() { codexServer = old })
	codexServer = func(_ context.Context, _ string, fn func(func(string, any, any) error) error) error {
		return fn(func(method string, args, result any) error {
			if method != "thread/list" {
				t.Fatal(method)
			}
			data, err := page(args.(map[string]any))
			if err != nil {
				return err
			}
			return json.Unmarshal([]byte(data), result)
		})
	}
}

func TestCodexPages(t *testing.T) {
	h := Homes{Codex: t.TempDir(), Claude: t.TempDir()}
	mockThreads(t, func(args map[string]any) (string, error) {
		switch args["cursor"] {
		case nil:
			return `{"data":[{"id":"a","updatedAt":3},{"id":"b","updatedAt":2}],"nextCursor":"older"}`, nil
		case "older":
			if args["limit"] == 1 {
				return `{"data":[{"id":"c","name":null,"preview":"last","updatedAt":1}],"nextCursor":"stop"}`, nil
			}
			return `{"data":[{"id":"c","name":"last","updatedAt":1}],"nextCursor":null}`, nil
		default:
			t.Fatalf("unexpected cursor: %v", args)
			return "", nil
		}
	})
	for _, limit := range []int{2, 3} {
		list, more, problems, err := List(t.Context(), h, core(t, nil), limit)
		if err != nil || len(problems) > 0 || len(list) != limit || more != (limit == 2) || list[0].ID != "a" || list[1].ID != "b" {
			t.Fatal(list, more, problems, err)
		}
		if limit == 3 && (list[2].ID != "c" || list[2].Title != "last") {
			t.Fatal(list)
		}
	}
}

func TestList(t *testing.T) {
	dir, now := t.TempDir(), time.Now().Truncate(time.Second)
	h := Homes{Claude: filepath.Join(dir, "claude"), Codex: filepath.Join(dir, "codex")}
	if err := os.Mkdir(h.Codex, 0o700); err != nil {
		t.Fatal(err)
	}
	said := func(entry, cwd string) string {
		return fmt.Sprintf(`{"type":"user","entrypoint":%q,"cwd":%q}`, entry, cwd)
	}
	project := filepath.Join(h.Claude, "projects", "p")
	long := `{"type":"assistant","text":"` + strings.Repeat("x", 300<<10) + `"}`
	put(t, filepath.Join(project, "named.jsonl"), now.Add(-time.Minute), `{"type":"mode"}`, said("cli", dir), said("cli", "/later"),
		`{"type":"ai-title","aiTitle":"By Claude"}`, `{"type":"custom-title","customTitle":"By  me"}`, `{"type":"last-prompt","lastPrompt":"last"}`, long)
	put(t, filepath.Join(project, "asked.jsonl"), now.Add(-3*time.Minute), said("cli", dir+"/gone"), `{"type":"last-prompt","lastPrompt":"Fix\nthis"}`)
	put(t, filepath.Join(project, "bot.jsonl"), now, said("sdk-cli", dir), `{"type":"ai-title","aiTitle":"A bot"}`)
	put(t, filepath.Join(project, "empty.jsonl"), now, `{"type":"mode"}`)
	put(t, filepath.Join(project, "named", "subagents", "agent.jsonl"), now, said("cli", dir), `{"type":"ai-title","aiTitle":"Sub"}`)
	mockThreads(t, func(map[string]any) (string, error) {
		return fmt.Sprintf(`{"data":[{"id":"c1","preview":"Codex","cwd":%q,"updatedAt":%d}]}`, dir, now.Add(-2*time.Minute).Unix()), nil
	})
	pid := child(t)
	label := func(address string, pid int) string {
		return fmt.Sprintf(`{"address":%q,"state":"live","pid":%d,"labels":{%q:"named@%d"},"status":{"app":"claude-code"}}`, address, pid, LabelKey, pid)
	}
	codex := `{"address":"t2","state":"live","foreground":{"pid":1,"name":"codex"}}`
	show := func(limit int, terminals ...string) string {
		t.Helper()
		list, more, problems, err := List(t.Context(), h, core(t, nil, terminals...), limit)
		if err != nil {
			t.Fatal(err)
		}
		out := fmt.Sprint(more, problems)
		for _, s := range list {
			out += fmt.Sprintf(" | %s %s %s%s missing=%t", s.ID, s.Title, s.State, s.Terminal, s.Missing)
		}
		return out
	}
	if got, want := show(9, label("t1", pid), codex),
		"false [] | named By me opent1 missing=false | c1 Codex maybe missing=false | asked Fix this closed missing=true"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got, want := show(1), "true [] | named By me closed missing=false"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// The agent was killed, its label stayed; the shell in front is no agent. Another machine's terminal says nothing here.
	dead := fmt.Sprintf(`{"address":"t1","state":"live","pid":%d,"labels":{%q:"named@999999"},"foreground":{"pid":2,"name":"zsh"}}`, pid, LabelKey)
	if got := show(1, dead, label("vps/t1", pid)); !strings.Contains(got, "closed") {
		t.Errorf("a stale label: %s", got)
	}
	mockThreads(t, func(map[string]any) (string, error) { return "", errors.New("old version") })
	if got := show(9); !strings.HasPrefix(got, "false [Codex: old version] | named") {
		t.Errorf("one agent failed: %s", got)
	}
}

func TestUnlabelledTerminalOnlyAffectsItsFolder(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	list := []Session{{Agent: "codex", Folder: a}, {Agent: "codex", Folder: b}, {Agent: "claude", Folder: b}}
	term := hcx.Terminal{State: "live", CWD: a, Foreground: &hcx.Process{Name: "codex", CWD: b}}
	place(list, []hcx.Terminal{term})
	if list[0].State != Closed || list[1].State != Maybe || list[2].State != Closed {
		t.Fatal(list)
	}
	term.Foreground.CWD = ""
	place(list, []hcx.Terminal{term})
	if list[0].State != Maybe || list[1].State != Closed {
		t.Fatal(list)
	}
}

func TestLabel(t *testing.T) {
	in := func() io.Reader { return strings.NewReader(`{"session_id":"abc","source":"startup"}`) }
	front := func(pid int) string {
		return fmt.Sprintf(`{"address":"t1","foreground":{"pid":%d,"name":"claude"}}`, pid)
	}
	var labels []string
	own := os.Getpid()
	if err := Label(t.Context(), core(t, &labels, `{"address":"t1"}`, front(own)), in(), "t1", os.Getppid()); err != nil {
		t.Fatal(err)
	}
	if want := []string{fmt.Sprintf("--json t1 %s=abc@%d", LabelKey, own)}; !slices.Equal(labels, want) {
		t.Fatalf("labels %q, want %q", labels, want)
	}
	labels = nil
	if err := Label(t.Context(), core(t, &labels, front(child(t))), in(), "t1", own); err != nil || labels != nil {
		t.Fatalf("an agent outside the terminal: %v, %q", err, labels)
	}
	if err := Label(t.Context(), core(t, &labels), in(), "", own); err != nil || labels != nil {
		t.Fatalf("outside Herdr: %v, %q", err, labels)
	}
	if err := Label(t.Context(), core(t, &labels), strings.NewReader(`{}`), "t1", own); err == nil {
		t.Fatal("no session ID, no error")
	}
}

func TestSetHook(t *testing.T) {
	dir := t.TempDir()
	h := Homes{Claude: filepath.Join(dir, "claude"), Codex: filepath.Join(dir, "codex")}
	trusted, old := 0, trustCodex
	t.Cleanup(func() { trustCodex = old })
	trustCodex = func(context.Context) error { trusted++; return nil }
	if hooks, err := h.Hooks(); err != nil || len(hooks) != 0 {
		t.Fatalf("agents never used here: %v, %v", hooks, err)
	}
	const mine = `{
  "zeta": "a < b",
  "hooks": {
    "Stop": [],
    "SessionStart": [
      {
        "matcher": "startup",
        "hooks": [
          {
            "type": "command",
            "command": "mine"
          }
        ]
      }
    ]
  },
  "alpha": 1.50
}
`
	real := filepath.Join(dir, "dotfiles.json")
	put(t, real, time.Now(), strings.TrimSuffix(mine, "\n"))
	for _, d := range []string{h.Claude, h.Codex} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(h.Claude, "settings.json")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	set := func(key string, on bool) string {
		t.Helper()
		for range 2 { // the second call changes nothing
			if err := h.SetHook(t.Context(), key, on); err != nil {
				t.Fatal(err)
			}
		}
		hooks, err := h.Hooks()
		if err != nil || !slices.ContainsFunc(hooks, func(k Hook) bool { return k.Agent == key && k.On == on }) {
			t.Fatalf("%s %t: %v, %v", key, on, hooks, err)
		}
		path, _ := h.file(key)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	got := set("claude", true)
	if strings.Count(got, "session-hook") != 1 || !strings.Contains(got, `"a < b"`) || strings.Index(got, "zeta") > strings.Index(got, "alpha") {
		t.Fatalf("settings with the hook:\n%s", got)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link became a file: %v, %v", info, err)
	}
	if got := set("claude", false); got != mine {
		t.Fatalf("settings after the hook:\n%s", got)
	}
	set("codex", true)
	if trusted != 2 {
		t.Fatalf("Codex asked to trust %d times, want 2", trusted)
	}
	path, _ := h.file("codex")
	var file struct {
		Hooks map[string][]json.RawMessage
	}
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	file.Hooks[event] = append(file.Hooks[event], json.RawMessage(`{"hooks":[{"command":"later"}]}`))
	data, _ = json.Marshal(file)
	put(t, path, time.Now(), string(data))
	set("codex", false)
	data, _ = os.ReadFile(path)
	if err := json.Unmarshal(data, &file); err != nil || len(file.Hooks[event]) != 2 || !strings.Contains(string(file.Hooks[event][1]), "later") {
		t.Fatalf("a later hook lost its place: %s", data)
	}
	put(t, real, time.Now(), `{broken`)
	if err := h.SetHook(t.Context(), "claude", true); err == nil {
		t.Fatal("broken settings were replaced")
	}
	if err := h.SetHook(t.Context(), "pi", true); err == nil {
		t.Fatal("an agent without hooks was accepted")
	}
}

func TestCodexTrustFailure(t *testing.T) {
	dir := t.TempDir()
	h := Homes{Codex: dir, Claude: filepath.Join(dir, "claude")}
	path, _ := h.file("codex")
	put(t, path, time.Now(), `{"other":true}`)
	old := trustCodex
	t.Cleanup(func() { trustCodex = old })
	refused := errors.New("trust failed")
	trustCodex = func(context.Context) error { return refused }
	if err := h.SetHook(t.Context(), "codex", true); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	if hooks, err := h.Hooks(); err != nil || len(hooks) != 1 || hooks[0].On {
		t.Fatal(hooks, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var settings map[string]bool
	if err := json.Unmarshal(data, &settings); err != nil || !settings["other"] {
		t.Fatal(string(data), err)
	}
	trustCodex = func(context.Context) error { return nil }
	if err := h.SetHook(t.Context(), "codex", true); err != nil {
		t.Fatal(err)
	}
	trustCodex = func(context.Context) error { return refused }
	if err := h.SetHook(t.Context(), "codex", true); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	if hooks, err := h.Hooks(); err != nil || len(hooks) != 1 || !hooks[0].On {
		t.Fatal("removed a pre-existing hook", hooks, err)
	}
}
