package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"herdr-tools/ws/internal/bot"
	"herdr-tools/ws/internal/botjournal"
	"herdr-tools/ws/internal/botrun"
	"herdr-tools/ws/internal/install"
	"herdr-tools/ws/internal/source/telegram"
	"herdr-tools/ws/internal/testutil"
)

const terminal = `
import os, pty, select, signal, subprocess, sys, termios
master, slave = pty.openpty()
mode = termios.tcgetattr(slave)
with subprocess.Popen(sys.argv[2:], stdin=slave, stdout=slave, stderr=slave) as p:
    out = b""
    try:
        while b"Telegram token: " not in out:
            assert select.select([master], [], [], 4)[0], "no token prompt"
            out += os.read(master, 4096)
        assert not termios.tcgetattr(slave)[3] & termios.ECHO
        if sys.argv[1] == "interrupt":
            p.send_signal(signal.SIGINT)
        else:
            os.write(master, sys.stdin.buffer.readline())
        p.wait(5)
        assert termios.tcgetattr(slave) == mode, "terminal not restored"
        while select.select([master], [], [], 0)[0]:
            out += os.read(master, 4096)
        sys.stdout.buffer.write(out)
        assert p.returncode == {"ok": 0, "duplicate": 2}.get(sys.argv[1], 1)
    finally:
        if p.poll() is None:
            p.kill()
`

func TestConnectTelegram(t *testing.T) {
	const token = "222222:FAKE_secret-1234"
	var calls, sends atomic.Int32
	release := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bot" + token + "/getMe":
			if calls.Add(1) == 1 {
				w.WriteHeader(401)
				fmt.Fprintf(w, `{"description":%q,"error_code":401}`, token)
				return
			}
			io.WriteString(w, `{"ok":true,"result":{"id":222222,"username":"DemoBot"}}`)
		case "/bot" + token + "/getUpdates":
			var poll struct{ Offset int64 }
			if json.NewDecoder(r.Body).Decode(&poll) != nil {
				t.Error("invalid poll")
			}
			if poll.Offset == 93 {
				<-r.Context().Done()
				return
			}
			fmt.Fprintf(w, `{"ok":true,"result":[{"update_id":90,"message":{"date":%d,"text":"/start",
				"from":{"id":51,"first_name":"Ann"},"chat":{"type":"private","id":81}}},
				{"update_id":92,"message":{"text":"job","from":{"id":51},"chat":{"type":"private","id":81}}}]}`, time.Now().Unix())
		case "/bot" + token + "/sendMessage":
			var msg struct {
				Text string
				Chat int64 `json:"chat_id"`
			}
			if json.NewDecoder(r.Body).Decode(&msg) != nil || msg.Chat != 81 {
				t.Error("invalid delivery")
			}
			switch n := sends.Add(1); {
			case n == 1 && msg.Text == "remaining":
			case n == 2 && msg.Text == "slow":
				<-release
			default:
				t.Error("unexpected part")
			}
			io.WriteString(w, `{"ok":true,"result":{"message_id":42}}`)
		default:
			t.Error("unexpected Telegram request")
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	defer close(release)
	home := t.TempDir()
	c := command{t, filepath.Join(home, ".local/bin/herdr-bots"), install.BotsDir(home)}
	security := filepath.Join(home, "security")
	testutil.WriteFile(t, security, `#!/bin/sh
test "$#" = 1 && test "$1" = -i || exit 1
read -r line
set -- $line
file="$HOME/$5.secret"
case "$1" in
  add-generic-password) printf %s "$8" > "$file" && test "$STOP_AFTER_WRITE" != yes ;;
  find-generic-password) /usr/bin/xxd -r -p "$file" ;;
  delete-generic-password) /bin/rm "$file" ;;
  *) exit 2 ;;
esac
`)
	must(t, os.Chmod(security, 0700))
	overlay := filepath.Join(home, "overlay.json")
	testutil.WriteFile(t, overlay, `{"Replace":{"../../internal/trash/trash.go":"testdata/trash.go"}}`)
	flags := "-X herdr-tools/ws/internal/keychain.security=" + security + " -X herdr-tools/ws/internal/source/telegram.api=" + server.URL
	build := exec.CommandContext(t.Context(), "go", "build", "-overlay", overlay, "-ldflags", flags, "-o", c.bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", home+":"+os.Getenv("PATH"))
	testutil.WriteFile(t, filepath.Join(home, ".local/bin/codex"), "#!/bin/sh\nexit 1\n")
	must(t, os.Chmod(filepath.Join(home, ".local/bin/codex"), 0700))
	t.Setenv("HC_SESSION", "telegram-test")
	testutil.WriteFile(t, filepath.Join(home, "hc"), `#!/bin/sh
if [ "$1" = connect ]; then echo '{"result":{"terminals":[]}}'; exit; fi
echo '{"terminals":[]}'
exec /bin/sleep 30
`)
	must(t, os.Chmod(filepath.Join(home, "hc"), 0700))
	b := decode[bot.Bot](t, c.ok("new", "-trust", "-agent", "codex", "-name", "Demo", "-tidy=false", "-json", "demo"))
	state := filepath.Join(c.root, "state/bots", b.ID)
	secret := filepath.Join(home, b.ID+".secret")
	if runtime.GOOS == "linux" {
		secret = filepath.Join(state, "telegram.token")
	}
	safe := func(s string) string {
		t.Helper()
		if strings.Contains(s, token) || strings.Contains(s, fmt.Sprintf("%x", token)) {
			t.Fatal("token leaked")
		}
		return s
	}
	checkFiles := func() {
		must(t, filepath.WalkDir(c.root, func(path string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() && path != secret {
				safe(c.read(path))
			}
			return err
		}))
	}
	connect := func(mode string) string {
		slug := "demo"
		if mode == "duplicate" {
			slug = "other"
		}
		cmd := exec.CommandContext(t.Context(), "python3", "-c", terminal, mode, c.bin, "connect", "telegram", "-bot", slug)
		cmd.Stdin = strings.NewReader(token + "\n")
		out, err := cmd.CombinedOutput()
		s := safe(string(out))
		if err != nil {
			t.Fatal(err, s)
		}
		return s
	}
	show := func() bot.Telegram { return decode[bot.Bot](t, safe(c.ok("show", "-json", "-bot", "demo"))).Telegram }
	missing := func() {
		if _, err := os.Stat(secret); !os.IsNotExist(err) {
			t.Fatal("unexpected stored token", err)
		}
	}
	connect("interrupt")
	if !strings.Contains(connect("failed"), "401") || show().Binding != "" {
		t.Fatal("accepted invalid token")
	}
	missing()
	if !strings.Contains(connect("ok"), "/start to @DemoBot") || show().ID != 222222 {
		t.Fatal("missing connection")
	}
	first := show()
	ctx, stop := context.WithTimeout(t.Context(), 12*time.Second)
	defer stop()
	var logs bytes.Buffer
	serve := exec.CommandContext(ctx, c.bin, "serve")
	serve.Stdout, serve.Stderr = &logs, &logs
	must(t, serve.Start())
	for ctx.Err() == nil {
		data, _ := os.ReadFile(filepath.Join(state, "state.json"))
		view, _ := os.ReadFile(filepath.Join(c.root, "state/pub/status.json"))
		if bytes.Contains(data, []byte(`"offset":93`)) && bytes.Contains(view, []byte(`"user":51`)) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = serve.Process.Signal(syscall.SIGTERM)
	err := serve.Wait()
	safe(logs.String())
	must(t, err)
	checkFiles()
	if runs, _ := os.ReadDir(filepath.Join(c.root, "state/runs")); len(runs) != 0 {
		t.Fatal("unexpected job")
	}
	confirm := func(code int, id string) {
		safe(c.run(code, "", "connect", "telegram", "-bot", "demo", "-owner", id, "-json"))
	}
	confirm(2, "0")
	confirm(2, "52")
	original := c.read(filepath.Join(state, "state.json"))
	c.state("bots/"+b.ID+"/state.json", strings.Replace(original, `"chat":81`, `"chat":91`, 1))
	confirm(2, "51")
	c.state("bots/"+b.ID+"/state.json", original)
	confirm(0, "51")
	confirm(2, "51")
	for _, enabled := range []string{"true", "false"} {
		safe(c.ok("set", "-bot", "demo", "-json", "-telegram-tidy="+enabled))
		if tg := show(); tg.Owner != 51 || tg.Chat != 81 || tg.OwnerName != "Ann" || tg.Tidy != (enabled == "true") {
			t.Fatal("bad owner or summary setting")
		}
	}
	checkFiles()
	must(t, os.Rename(secret, secret+".saved"))
	testutil.WriteFile(t, filepath.Join(secret, "busy"), "")
	safe(c.run(1, "", "disconnect", "telegram", "-bot", "demo"))
	if show().Binding != first.Binding {
		t.Fatal("lost the binding after token deletion failed")
	}
	must(t, os.RemoveAll(secret))
	must(t, os.Rename(secret+".saved", secret))
	safe(c.ok("disconnect", "telegram", "-bot", "demo"))
	missing()
	if show() != (bot.Telegram{}) {
		t.Fatal("connection survived disconnect")
	}
	connect("ok")
	if show().Binding == first.Binding {
		t.Fatal("reused binding")
	}
	c.problem(2, "set", "-bot", b.ID, "-json", "-telegram-tidy=true", "-binding", show().Binding)
	confirm(2, "51")
	view := decode[snapshot](t, safe(c.ok("status", "-json")))
	view.Bots[0].Telegram.Binding = show().Binding
	c.state("pub/status.json", encode(t, view))
	confirm(2, "51")

	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	serve = exec.CommandContext(ctx, c.bin, "serve")
	serve.Stdout, serve.Stderr = &logs, &logs
	must(t, serve.Start())
	defer func() {
		if serve.ProcessState == nil {
			cancel()
			serve.Wait()
		}
	}()
	wait := func(ok func() bool) {
		t.Helper()
		for !ok() {
			if ctx.Err() != nil {
				t.Fatal("Telegram delivery timeout")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	approve := func() {
		binding := show().Binding
		wait(func() bool {
			s := decode[struct{ Telegram telegram.State }](t, safe(c.read(filepath.Join(state, "state.json")))).Telegram
			v := decode[snapshot](t, safe(c.read(filepath.Join(c.root, "state/pub/status.json")))).bot(b.ID).Telegram
			return s.Binding == binding && v.Binding == binding && s.Request.User == 51 && v.Request.User == 51
		})
		confirm(0, "51")
	}
	approve()
	current, err := bot.Load(c.root, b.Slug)
	must(t, err)
	c.problem(2, "disconnect", "telegram", "-bot", b.ID, "-json", "-binding", "")
	c.problem(2, "set", "-bot", b.ID, "-json", "-binding", current.Telegram.Binding, "-telegram-tidy=true", "-paused=true")
	for _, args := range [][]string{{"set", "-telegram-tidy=true"}, {"disconnect", "telegram"}} {
		t.Run(args[0]+" stale binding", func(t *testing.T) {
			cmd := command{t, c.bin, c.root}
			msg := cmd.problem(4, append(args, "-bot", b.ID, "-json", "-binding", first.Binding)...)
			if !strings.Contains(msg, "Telegram connection has changed") || show() != current.Telegram {
				t.Fatal("stale command changed the connection or missed the conflict", msg)
			}
			_, err := os.Stat(secret)
			must(t, err)
		})
	}
	safe(c.ok("set", "-bot", b.ID, "-telegram-tidy=true", "-binding", current.Telegram.Binding))
	if !show().Tidy {
		t.Fatal("current binding did not enable summaries")
	}
	job := func(parts ...botrun.Part) botrun.Run {
		r := botrun.Request{Bot: b.ID, UUID: bot.UUID(), Job: "notify", Now: time.Now(), Text: "Report"}.Queue().Run
		r.Delivery = &botrun.Delivery{Binding: current.Telegram.Binding, Chat: 81, Question: "Report", Parts: parts}
		if parts[0].MessageID != 0 {
			r.Status, r.EndedAt = "error", time.Now()
		}
		c.create(current, r)
		return r
	}
	detail := func(id string) *botrun.Run {
		out := safe(c.ok("chats", "show", "-bot", b.Slug, "-run", id, "-json"))
		return decode[botjournal.Detail](t, out).Run
	}
	failed := job(botrun.Part{Text: "confirmed", MessageID: 13, SentAt: time.Now()},
		botrun.Part{Text: "remaining", Error: "cannot reach Telegram", Attempts: 6})
	retry := decode[struct{ ID string }](t, safe(c.ok("retry", "-bot", b.Slug, "-json", failed.ID)))
	wait(func() bool { return detail(retry.ID).Status == "done" })
	if parts := detail(failed.ID).Delivery.Parts; parts[0].MessageID != 13 || parts[1].MessageID != 42 {
		t.Fatal("retry did not resume the original delivery")
	}
	slow := job(botrun.Part{Text: "slow"}, botrun.Part{Text: "private"})
	wait(func() bool { return sends.Load() == 2 })
	safe(c.ok("disconnect", "telegram", "-bot", b.Slug, "-binding", current.Telegram.Binding))
	connect("ok")
	approve()
	release <- struct{}{}
	wait(func() bool { return detail(slow.ID).Status == "skipped" })
	_ = serve.Process.Signal(syscall.SIGTERM)
	must(t, serve.Wait())
	safe(logs.String())
	if d := detail(slow.ID).Delivery; !d.Canceled || d.Parts[0].MessageID != 0 || sends.Load() != 2 {
		t.Fatal("old delivery survived reconnect")
	}
	c.ok("new", "-trust", "-agent", "codex", "-name", "Other", "-tidy=false", "-json", "other")
	if msg := connect("duplicate"); !strings.Contains(msg, "Demo") || decode[bot.Bot](t, c.ok("show", "-json", "-bot", "other")).Telegram.Binding != "" {
		t.Fatal(msg)
	}
	checkFiles()
	must(t, os.Rename(secret, secret+".saved"))
	testutil.WriteFile(t, filepath.Join(secret, "busy"), "")
	safe(c.run(1, "", "rm", "-bot", b.ID, "-yes"))
	if runtime.GOOS == "linux" {
		secret = filepath.Join(state+".removed", "telegram.token")
	}
	must(t, os.RemoveAll(secret))
	must(t, os.Rename(secret+".saved", secret))
	must(t, os.Chmod(current.Home, 0500))
	defer os.Chmod(current.Home, 0700)
	safe(c.run(1, "", "rm", "-bot", b.ID, "-yes"))
	missing()
	must(t, os.Chmod(current.Home, 0700))
	safe(c.ok("rm", "-bot", b.ID, "-yes"))
	missing()
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("state survived removal", err)
	}
	if tg := decode[struct{ Telegram telegram.State }](t, safe(c.read(filepath.Join(home, "trashed-demo/bot.json")))); tg.Telegram.Binding != "" {
		t.Fatal("trashed home still bound")
	}
	if runtime.GOOS == "darwin" {
		must(t, os.Rename(filepath.Join(home, "trashed-demo"), filepath.Join(home, "first")))
		b = decode[bot.Bot](t, c.ok("new", "-trust", "-agent", "codex", "-name", "Demo", "-json", "demo"))
		secret = filepath.Join(home, b.ID+".secret")
		t.Setenv("STOP_AFTER_WRITE", "yes")
		connect("failed")
		t.Setenv("STOP_AFTER_WRITE", "")
		if _, err := os.Stat(secret); err != nil || show().Binding != "" {
			t.Fatal("expected a token without a connection", err)
		}
		safe(c.ok("rm", "-bot", b.ID, "-yes"))
		if _, err := os.Stat(secret); !os.IsNotExist(err) {
			t.Error("token survived removal", err)
		}
	}
	b = decode[bot.Bot](t, c.ok("new", "-trust", "-agent", "codex", "-name", "Demo", "-json", "demo"))
	connect("ok")
	dir := filepath.Join(c.root, "bots", "demo")
	must(t, os.Chmod(dir, 0500))
	safe(c.run(1, "", "disconnect", "telegram", "-bot", b.ID))
	must(t, os.Chmod(dir, 0700))
	if show().Binding == "" {
		t.Fatal("expected the old binding")
	}
	safe(c.ok("disconnect", "telegram", "-bot", b.ID))
	if show().Binding != "" {
		t.Fatal("retry left the channel bound")
	}
	connect("ok")
}
