package hcx

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// hc 0.1.23 captures with paths, argv and bot IDs anonymized.
func fixture(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func reply(t *testing.T, output string, want ...string) Client {
	t.Helper()
	return Client{Run: func(ctx context.Context, in io.Reader, read func(io.Reader) error, args ...string) error {
		if !slices.Equal(args, want) || in != nil {
			t.Fatalf("hc %q, stdin %v, want %q without stdin", args, in, want)
		}
		return read(strings.NewReader(output))
	}}
}

func rpc(t *testing.T, method, params, file string) Client {
	t.Helper()
	return Client{Run: func(ctx context.Context, in io.Reader, read func(io.Reader) error, args ...string) error {
		if !slices.Equal(args, []string{"connect"}) || in == nil {
			t.Fatalf("hc %q, stdin %v", args, in)
		}
		b, err := io.ReadAll(in)
		if err != nil || !strings.HasSuffix(string(b), "\n") {
			t.Fatalf("request %q: %v", b, err)
		}
		var got, want any
		request := `{"jsonrpc":"2.0","id":1,"method":"` + method + `","params":` + params + `}`
		if json.Unmarshal(b, &got) != nil || json.Unmarshal([]byte(request), &want) != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("request %s, want %s", b, request)
		}
		if file == "" {
			return read(strings.NewReader(`{"result":{"started":true}}`))
		}
		return read(strings.NewReader(fixture(t, file)))
	}}
}

func TestStart(t *testing.T) {
	opts := StartOptions{
		Name: "bot-demo", CWD: "/work", Argv: []string{"/bin/cat"},
		Env:    map[string]string{"HERDR_BOT_ID": "demo", "PATH": "/bin:/usr/bin"},
		Labels: map[string]string{"herdr.bot": "demo", "herdr.bot.kind": "chat"},
	}
	const params = `{"argv":["/bin/cat"],"cwd":"/work","name":"bot-demo","no_parent":true,"wait":false,
		"env":{"HERDR_BOT_ID":"demo","PATH":"/bin:/usr/bin"},"labels":{"herdr.bot":"demo","herdr.bot.kind":"chat"}}`
	term, err := rpc(t, "terminal.run", params, "start.json").Start(t.Context(), opts)
	if err != nil || term.Address != "t1" || term.Name != opts.Name || term.Parent != "" || !reflect.DeepEqual(term.Labels, opts.Labels) {
		t.Fatalf("start: %+v, %v", term, err)
	}
	_, err = rpc(t, "terminal.run", params, "rpc-error.json").Start(t.Context(), opts)
	checkError(t, err, Error{"name_taken", `a live terminal is already named "bot-demo"`, "pick another name, or kill the one holding it"})
}

func TestListAndGet(t *testing.T) {
	terms, err := rpc(t, "terminal.list", `{"all":true}`, "list.json").List(t.Context())
	if err != nil || len(terms) != 2 || terms[0].Labels["herdr.bot"] != "demo" || terms[0].ExitCode != nil ||
		terms[1].Parent != "t1" || terms[1].State != "finished" || terms[1].ExitCode == nil || *terms[1].ExitCode != 0 {
		t.Fatalf("list: %+v, %v", terms, err)
	}
	term, err := reply(t, fixture(t, "probe-get.json"), "get", "--json", "t1").Get(t.Context(), "t1")
	if err != nil || term.State != "live" || term.Status != nil {
		t.Fatalf("silent: %+v, %v", term, err)
	}
	term, err = reply(t, fixture(t, "restart-done.json"), "get", "--json", "t2").Get(t.Context(), "t2")
	if err != nil || term.CWD != "/work/house" || term.Turn != 4 || term.Status == nil || term.Status.App != "m0" || term.Status.State != "idle" {
		t.Fatalf("idle: %+v, %v", term, err)
	}
}

func TestWait(t *testing.T) {
	for _, tc := range []struct {
		output, address, reason string
		ended                   bool
	}{
		{`{"children":[],"ended":false,"exit_code":null,"reason":"timeout","signal":null,"status":null,"terminal":"t6","turn":0}`, "t6", "timeout", false},
		{`{"children":[],"ended":true,"exit_code":null,"reason":"status","signal":null,"status":null,"terminal":"t6","turn":0}`, "t6", "status", true},
		{`{"children":[],"ended":true,"exit_code":0,"reason":"exit","signal":null,"status":null,"terminal":"t2","turn":0}`, "t2", "exit", true},
	} {
		c := reply(t, tc.output, "wait", "--json", "--timeout", "1.5", tc.address)
		res, err := c.Wait(t.Context(), tc.address, 1500*time.Millisecond)
		if err != nil || res.Ended != tc.ended || res.Reason != tc.reason || (res.ExitCode != nil) != (tc.reason == "exit") {
			t.Fatalf("wait %s: %+v, %v", tc.reason, res, err)
		}
	}
}

func TestSendAndControl(t *testing.T) {
	ctx := t.Context()
	const text = "--task\nПривет, «бот»"
	c := rpc(t, "terminal.send", `{"terminal":"t2","text":"--task\nПривет, «бот»","if":"idle"}`, "")
	if started, err := c.Send(ctx, "t2", text, true); err != nil || !started {
		t.Fatal(started, err)
	}
	c = rpc(t, "terminal.send", `{"terminal":"t2","text":"--task\nПривет, «бот»"}`, "")
	if _, err := c.Send(ctx, "t2", text, false); err != nil {
		t.Fatal(err)
	}

	if err := reply(t, `{"address":"t2","state":"finished","exit_code":null}`, "kill", "--json", "t2").Kill(ctx, "t2"); err != nil {
		t.Fatal(err)
	}
	if err := reply(t, `{"removed":"t2"}`, "rm", "--json", "t2").Remove(ctx, "t2"); err != nil {
		t.Fatal(err)
	}
}

func TestLargeSend(t *testing.T) {
	fakeHC(t, `cat > "$HOME/input"
echo '{"result":{"started":true}}'`)
	t.Setenv("PATH", os.Getenv("PATH")+":/bin")
	text := strings.Repeat("report", 256*1024)
	if _, err := (Client{}).Send(t.Context(), "t2", text, true); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), "input"))
	var req struct {
		Method string
		Params struct{ Terminal, Text, If string }
	}
	if err != nil || json.Unmarshal(data, &req) != nil || req.Method != "terminal.send" ||
		req.Params.Terminal != "t2" || req.Params.Text != text || req.Params.If != "idle" {
		t.Fatal(err, req.Method, len(req.Params.Text))
	}
}

func TestCallDeadlines(t *testing.T) {
	c := Client{Run: func(ctx context.Context, in io.Reader, read func(io.Reader) error, args ...string) error {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 120*time.Second || time.Until(deadline) <= time.Minute {
			t.Errorf("unexpected deadline for %s: %v", args[0], deadline)
		}
		return context.DeadlineExceeded
	}}
	_, _ = c.Start(t.Context(), StartOptions{})
	_, _ = c.Send(t.Context(), "t1", "task", true)
}

func checkError(t *testing.T, err error, want Error) {
	t.Helper()
	var got *Error
	if !errors.As(err, &got) || *got != want || !strings.Contains(err.Error(), want.Message) {
		t.Fatalf("error %v, want %+v", err, want)
	}
}

func fakeHC(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "hc"), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestSendErrors(t *testing.T) {
	fakeHC(t, `read -r request
case "$request" in
	*'"if":"idle"'*) echo '{"error":{"data":{"hint":"nothing was typed","kind":"status_mismatch"},"message":"t2 is working, not idle"}}';;
	*) echo '{"error":{"data":{"hint":"typing would answer its dialog; read its screen first (hc read t2), or --force","kind":"blocked"},"message":"t2 is blocked (waiting)"}}';;
esac`)
	c := Client{}
	_, err := c.Send(t.Context(), "t2", "task", true)
	checkError(t, err, Error{"status_mismatch", "t2 is working, not idle", "nothing was typed"})
	_, err = c.Send(t.Context(), "t2", "task", false)
	checkError(t, err, Error{"blocked", "t2 is blocked (waiting)", "typing would answer its dialog; read its screen first (hc read t2), or --force"})

	fakeHC(t, `echo '{"result":{"started":false,"status":"idle","turn":0}}'`)
	if started, err := c.Send(t.Context(), "t2", "task", true); started || err != nil {
		t.Fatal(started, err)
	}
	fakeHC(t, "echo 'connection failed' >&2; exit 10")
	_, err = c.Send(t.Context(), "t2", "task", true)
	var hcErr *Error
	if err == nil || errors.As(err, &hcErr) || !strings.Contains(err.Error(), "connection failed") {
		t.Fatalf("transport failure: %v", err)
	}
}
