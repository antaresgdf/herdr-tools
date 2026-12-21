package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/install"
	"herdr-tools/ws/internal/version"
)

func cliRun(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HERDR_APP_HOME", "")
	var out, errb bytes.Buffer
	code := run(context.Background(), args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestLSPInstallRefusesWhatItCannotDoBeforeDoingAnything(t *testing.T) {
	for _, c := range []struct {
		args []string
		why  string
	}{
		{[]string{"lsp", "install", "gopls", "-on", "vps"}, "takes its flags before the package names: -on"},
		{[]string{"lsp", "install", "-on", "vps", "-source", "/x", "gopls"}, "takes one of -on, -source and -missing"},
		{[]string{"lsp", "install", "-on", "vps", "-missing", "gopls"}, "takes one of -on, -source and -missing"},
		{[]string{"lsp", "install", "-missing", "-source", "/x", "gopls"}, "takes one of -on, -source and -missing"},
		{[]string{"lsp", "install", "-on", "vps"}, "name the packages to install"},
		{[]string{"lsp", "install"}, "name the packages to install"},
	} {
		code, _, stderr := cliRun(t, c.args...)
		if code != 2 || !strings.Contains(stderr, c.why) {
			t.Errorf("%v: code %d, %q; want 2 and %q", c.args, code, stderr, c.why)
		}
	}
}

func TestUsageErrorsExitTwo(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"nope"},
		{"install"},
		{"install", "-on", "vps", "-from", "/x"},
		{"install", "-on", "vps", "-keep-newer"},
		{"fs"},
		{"fs", "nope"},
		{"fs", "read"},
		{"fs", "write", "/x"},
		{"fs", "write", "-new", "-expect", "1:2", "/x"},
		{"install", "extra"},
		{"install", "-on", ""},
		{"doctor", "vps"},
		{"unlock", "id_rsa"},
		{"unlock", "-serve"},
		{"unlock", "/a", "/b"},
		{"login"},
		{"login", "vps", "box"},
		{"login", "-check", "-key", "/k", "vps"},
		{"login", "-key", "id_rsa", "vps"},
		{"login", "-keychain", "vps"},
		{"doctor", "-on", ""},
		{"lsp"},
		{"lsp", "nope"},
		{"lsp", "install"},
		{"lsp", "ensure", "extra"},
		{"diagram"},
		{"diagram", "a", "b"},
		{"diagram", "-nope", "a"},
		{"diagram", "-region", "0,0,1,1", "a"},
		{"diagram", "-png", "a"},
		{"diagram", "-png", "-out", "/tmp/x.png", "a"},
		{"diagram", "-png", "-out", "/tmp/x.png", "-px", "1x1", "-max", "9", "a"},
		{"diagram", "-png", "-out", "/tmp/x.png", "-px", "big", "a"},
		{"diagram", "-png", "-out", "/tmp/x.png", "-max", "9", "-region", "1,2", "a"},
		{"update"},
		{"update", "vps"},
		{"update", "-on", "vps"},
		{"update", "-on", "vps", "-check", "-step", "mods"},
		{"update", "-check"},
		{"update", "-agents", "-on", "vps"},
		{"update", "-agent", "codex", "-agents"},
		{"update", "-agent", "gemini"},
	} {
		if code, _, _ := cliRun(t, args...); code != 2 {
			t.Errorf("%v exited %d, want 2", args, code)
		}
	}
}

// An unset variable in a script, or a machine named without -on, must not turn
// "one release" or "that machine" into everything here.
func TestUninstallRemovesNothingWhenItsArgumentsAreNotWhatWasMeant(t *testing.T) {
	for _, c := range []struct {
		args []string
		why  string
	}{
		{[]string{"-version", ""}, "-version is empty"},
		{[]string{"-on", ""}, "-on is empty"},
		{[]string{"-on", "", "-version", "1.0.0"}, "-on is empty"},
		{[]string{"vps", "-version", "1.0.0"}, "takes flags only, nothing was removed: vps"},
		{[]string{"1.0.0"}, "takes flags only, nothing was removed: 1.0.0"},
	} {
		data := t.TempDir()
		kept := filepath.Join(data, "herdr-tools", "state.json")
		if err := os.MkdirAll(filepath.Dir(kept), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(kept, []byte(`{"version":"1.0.0"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", t.TempDir())
		t.Setenv("XDG_DATA_HOME", data)
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		var out, errb bytes.Buffer
		code := run(context.Background(), append([]string{"uninstall"}, c.args...), &out, &errb)
		if code != 2 || !strings.Contains(errb.String(), c.why) {
			t.Errorf("%v: code %d, %q; want 2 and %q", c.args, code, errb.String(), c.why)
		}
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%v removed the install: %v", c.args, err)
		}
	}
}

func TestVersionIsJSON(t *testing.T) {
	code, out, _ := cliRun(t, "version")
	var info version.Info
	if err := json.Unmarshal([]byte(out), &info); code != 0 || err != nil || info != version.Get() {
		t.Fatalf("version: %d %q %v", code, out, err)
	}
}

func TestNothingInstalledFailsPlainly(t *testing.T) {
	for _, args := range [][]string{{"doctor"}, {"uninstall"}, {"lsp", "ls"}, {"lsp", "ensure"}, {"diagram", "flowchart LR"}, {"diagram", "-appearance", "dark", "--", "---\ntitle: x\n---\nflowchart LR"}} {
		code, _, errs := cliRun(t, args...)
		if code != 1 || errs == "" {
			t.Errorf("%v: exit %d %q, want 1 with a reason", args, code, errs)
		}
	}
}

func TestARendererFailureExitsOneWhateverItsOwnCode(t *testing.T) {
	for _, script := range []string{"exit 3", "exit 2", "kill -9 $$"} {
		err := exec.Command("sh", "-c", script).Run()
		var exit *exitError
		if !errors.As(rendererExit(err), &exit) || exit.code != 1 {
			t.Errorf("%s: %v, want exit code 1", script, rendererExit(err))
		}
	}
	plain := errors.New("no release")
	if rendererExit(plain) != plain {
		t.Error("an error of herdr-tools' own stays as it is")
	}
}

func TestARegionAndItsPixelsAreRead(t *testing.T) {
	r, err := parseRegion("-50.5, 10,200,100", "1600x900", 0)
	if err != nil || r.Box != (install.Box{X: -50.5, Y: 10, Width: 200, Height: 100}) || r.Width != 1600 || r.Height != 900 {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err := parseRegion("", "", 4096); err != nil || r.Box != (install.Box{}) || r.Max != 4096 {
		t.Fatalf("whole diagram: %+v %v", r, err)
	}
}

func TestFsWriteExitsFourOverAFileThatChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.txt")
	stdin = strings.NewReader("mine")
	defer func() { stdin = os.Stdin }()
	code, out, errb := cliRun(t, "fs", "write", "-new", path)
	var st struct {
		Size  int64  `json:"size"`
		Stamp string `json:"stamp"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &st) != nil || st.Size != 4 {
		t.Fatalf("%d %q %q", code, out, errb)
	}
	stdin = strings.NewReader("again")
	if code, out, _ := cliRun(t, "fs", "write", "-expect", "1:1:1:1", path); code != conflictCode || !strings.Contains(out, `"size":4`) {
		t.Fatalf("a changed file exits %d with its stat, got %d %q", conflictCode, code, out)
	}
}

func TestFsWriteWaitsForAnotherFsWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.txt")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	paths, err := install.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := install.LockWrites(paths)
	if err != nil {
		t.Fatal(err)
	}
	stdin = strings.NewReader("mine")
	defer func() { stdin = os.Stdin }()
	done := make(chan int)
	go func() {
		var out, errb bytes.Buffer
		done <- run(context.Background(), []string{"fs", "write", "-new", path}, &out, &errb)
	}()
	select {
	case code := <-done:
		t.Fatalf("it did not wait: exit %d", code)
	case <-time.After(200 * time.Millisecond):
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("nothing is written while another write holds the lock")
	}
	unlock()
	if code := <-done; code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// The test binary is herdr-tools for the runs that start themselves (unlock -serve, login -serve).
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == "unlock" || os.Args[1] == "login") {
		main()
	}
	os.Exit(m.Run())
}

func TestUnlockOnTakesThePassphraseOnceAndGivesItToTheMachineOnStdin(t *testing.T) {
	dir := t.TempDir()
	// An hc that keeps its arguments and stdin, and fails the first run as the machine would.
	hc := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> '" + dir + "/args'\ncat >> '" + dir + "/stdin'\n" +
		"[ -e '" + dir + "/ran' ] && exit 0\ntouch '" + dir + "/ran'\necho 'herdr-tools: the passphrase is wrong' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "hc"), []byte(hc), 0o755); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "data")
	if err := os.MkdirAll(filepath.Join(data, "herdr-tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "herdr-tools", "state.json"), []byte(`{"version":"1.2.3"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "PATH="+dir+":/usr/bin:/bin", "HOME="+dir, "XDG_DATA_HOME="+data, "XDG_STATE_HOME="+dir)
	for i, want := range []string{`{"ok":false,"error":"the passphrase is wrong"}`, `{"ok":true}`} {
		cmd := exec.Command(os.Args[0], "unlock", "-on", "vps", "/home/me/.ssh/id_rsa")
		cmd.Env = env
		out, err := cmd.Output() // it ends while the one that takes the passphrase waits
		var offer struct {
			Port  int
			Token string
		}
		if err != nil || json.Unmarshal(out, &offer) != nil || offer.Token == "" {
			t.Fatalf("%v: %q", err, out)
		}
		conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", offer.Port))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fmt.Fprintf(conn, "%s\nsecret %d\n", offer.Token, i)
		_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
		reply, err := io.ReadAll(conn)
		if err != nil || strings.TrimSpace(string(reply)) != want {
			t.Fatalf("%v: %q, want %q", err, reply, want)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "stdin")); string(got) != "secret 0\nsecret 1\n" {
		t.Fatalf("stdin there: %q", got)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if strings.Contains(string(args), "secret") || !strings.HasPrefix(string(args), "exec\n-i\n--on\nvps\n") || !strings.Contains(string(args), "versions/1.2.3\nvps\nunlock\n/home/me/.ssh/id_rsa\n") {
		t.Fatalf("args: %q", args)
	}
}

func TestLoginGivesThePasswordToHcInATerminalAndInNoArgument(t *testing.T) {
	dir := t.TempDir()
	hc := `#!/bin/sh
cd '` + dir + `'
echo "$@" >> args
if [ "$1" = connect ]; then
  cat > /dev/null
  echo '{"jsonrpc":"2.0","id":1,"result":{"name":"vps","target":"me@vps","state":"connected"}}'
  exit
fi
[ -t 0 ] || { echo 'logging in needs a terminal' >&2; exit 2; }
stty -echo
printf "me@vps's password: " > /dev/tty
read -r word < /dev/tty
[ "$word" = 'secret $x' ] || exit 1
`
	if err := os.WriteFile(filepath.Join(dir, "hc"), []byte(hc), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "login", "vps")
	cmd.Env = append(os.Environ(), "PATH="+dir+":/usr/bin:/bin", "HOME="+dir)
	out, err := cmd.Output()
	var offer struct {
		Port  int
		Token string
	}
	if err != nil || json.Unmarshal(out, &offer) != nil || offer.Token == "" {
		t.Fatalf("%v: %q", err, out)
	}
	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", offer.Port))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fmt.Fprintf(conn, "%s\nsecret $x\n", offer.Token)
	_ = conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	reply, err := io.ReadAll(conn)
	if err != nil || strings.TrimSpace(string(reply)) != `{"ok":true}` {
		t.Fatalf("%v: %q", err, reply)
	}
	if args, _ := os.ReadFile(filepath.Join(dir, "args")); string(args) != "machine login vps\nconnect\n" {
		t.Fatalf("args: %q", args)
	}
}
