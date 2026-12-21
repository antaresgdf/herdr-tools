package machinelogin

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"herdr-tools/ws/internal/hcx"
	"herdr-tools/ws/internal/unlock"
)

// The test binary is the askpass program of the ssh-add that WithKey starts.
func TestMain(m *testing.M) {
	if os.Getenv(unlock.AskpassEnv) != "" {
		os.Exit(unlock.Answer(os.Stdin, os.Stdout))
	}
	os.Exit(m.Run())
}

// fakeHC answers each ConnectMachine with the next of its machines, the last one again.
type fakeHC struct {
	machines []hcx.Machine
	asked    int
}

func (f *fakeHC) ConnectMachine(context.Context, string) (hcx.Machine, error) {
	m := f.machines[min(f.asked, len(f.machines)-1)]
	f.asked++
	return m, nil
}

func states(names ...string) *fakeHC {
	f := &fakeHC{}
	for _, s := range names {
		f.machines = append(f.machines, hcx.Machine{Name: "vps", Target: "me@vps:2222", State: s})
	}
	return f
}

func script(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\ndir='"+dir+"'\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// home is a HOME of the test's own with programs first in PATH, and its .ssh.
func home(t *testing.T) (dir, ssh string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "htl") // an agent's socket path must be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ssh = filepath.Join(dir, ".ssh")
	if err := os.Mkdir(ssh, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("SSH_AUTH_SOCK", "")
	return dir, ssh
}

func keygen(t *testing.T, path, kind, passphrase string, more ...string) {
	t.Helper()
	args := append([]string{"-q", "-t", kind, "-N", passphrase, "-C", "me here", "-f", path}, more...)
	if out, err := exec.Command("ssh-keygen", args...).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v %s", err, out)
	}
}

func agent(t *testing.T, dir string) {
	t.Helper()
	sock := filepath.Join(dir, "s")
	cmd := exec.Command("ssh-agent", "-D", "-a", sock)
	if err := cmd.Start(); err != nil {
		t.Skip("no ssh-agent here: ", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for i := 0; ; i++ {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		if i > 200 {
			t.Fatal("ssh-agent does not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Setenv("SSH_AUTH_SOCK", sock)
}

func TestKeysThatAreEnoughConnectWithoutAQuestion(t *testing.T) {
	dir, _ := home(t)
	script(t, dir, "ssh", `touch "$dir/ran"`)
	c, err := Look(context.Background(), states("connected"), "vps")
	if err != nil || c.State != Connected {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran")); err == nil {
		t.Fatal("ssh need not run again")
	}
}

func TestTheCheckNamesTheKeysHereAndWhatTheServerSaidOfThem(t *testing.T) {
	dir, ssh := home(t)
	agent(t, dir)
	keygen(t, filepath.Join(ssh, "id_ed25519"), "ed25519", "words")
	keygen(t, filepath.Join(ssh, "work"), "ed25519", "")
	// An old PEM key without its .pub: its public part is behind the passphrase.
	keygen(t, filepath.Join(ssh, "old"), "rsa", "words", "-m", "PEM")
	_ = os.Remove(filepath.Join(ssh, "old.pub"))
	if err := os.WriteFile(filepath.Join(ssh, "config"), []byte("Host *\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("ssh-add", filepath.Join(ssh, "work")).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	fp := func(name string) string {
		return describe(context.Background(), filepath.Join(ssh, name)).fingerprint
	}
	script(t, dir, "ssh", `echo "$@" >> "$dir/args"
[ "$1" = -G ] && { echo 'user me'; echo 'hostname 10.0.0.7'; echo 'identityfile ~/.ssh/id_rsa'; echo 'identityfile ~/.ssh/work'; exit; }
cat >&2 <<END
debug1: Authentications that can continue: publickey,password
debug1: Offering public key: $HOME/.ssh/work ED25519 `+fp("work")+` agent
debug1: Offering public key: $HOME/.ssh/id_ed25519 ED25519 `+fp("id_ed25519")+`
debug1: Server accepts key: $HOME/.ssh/id_ed25519 ED25519 `+fp("id_ed25519")+`
me@vps: Permission denied (publickey,password).
END
exit 255
`)
	c, err := Look(context.Background(), states("needs_login"), "vps")
	if err != nil {
		t.Fatal(err)
	}
	if c.State != NeedsLogin || c.User != "me" || c.Host != "10.0.0.7" || !slices.Equal(c.Methods, []string{"publickey", "password"}) {
		t.Fatalf("%+v", c)
	}
	for i := range c.Keys {
		c.Keys[i].fingerprint = ""
	}
	want := []Key{
		{Path: filepath.Join(ssh, "work"), Type: "ED25519", Comment: "me here", Agent: true, Server: "refused"},
		{Path: filepath.Join(ssh, "id_ed25519"), Type: "ED25519", Comment: "me here", Locked: true, Server: "accepted"},
		{Path: filepath.Join(ssh, "old"), Locked: true},
	}
	if !slices.Equal(c.Keys, want) {
		t.Fatalf("%+v", c.Keys)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	if !strings.Contains(string(args), "BatchMode=yes") || !strings.Contains(string(args), "-p 2222 -- me@vps exit\n") {
		t.Fatalf("ssh got %s", args)
	}
}

func TestWhatTheServerAnswersDecidesTheState(t *testing.T) {
	for _, c := range []struct{ said, state, why string }{
		{"debug1: Connecting to vps\nssh: connect to host vps port 22: Connection refused\n", Unreachable, "ssh: connect to host vps port 22: Connection refused"},
		{"No ED25519 host key is known for vps and you have requested strict checking.\nHost key verification failed.\n", HostKey, "this computer does not know the server's key"},
		{"@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @\nHost key verification failed.\n", HostKey, "the server's key is not the one this computer knows: the server was reinstalled, or another one answers"},
		{"me@vps: Permission denied (publickey,keyboard-interactive).\n", NeedsLogin, ""},
	} {
		if p := readProbe(c.said, false); p.state != c.state || p.why != c.why {
			t.Errorf("%q: %+v", c.said, p)
		}
	}
}

func TestTheMachinesTargetBecomesSSHsArguments(t *testing.T) {
	for target, want := range map[string]string{
		"vps": "-- vps", "me@10.0.0.7": "-- me@10.0.0.7", "me@10.0.0.7:2222": "-p 2222 -- me@10.0.0.7",
		"me@[fe80::1]:22": "-p 22 -- me@fe80::1", "fe80::1": "-- fe80::1", "-oProxyCommand=x": "-- -oProxyCommand=x",
	} {
		if got := strings.Join(destination(target), " "); got != want {
			t.Errorf("%s: %q, want %q", target, got, want)
		}
	}
}

func TestAKeyGoesToTheAgentAndHcConnectsWithIt(t *testing.T) {
	dir, ssh := home(t)
	agent(t, dir)
	key := filepath.Join(ssh, "id_ed25519")
	keygen(t, key, "ed25519", "two words")
	hc := states("needs_login", "connected")
	for _, c := range []struct{ passphrase, want string }{
		{"", "the key has a passphrase: enter it"},
		{"wrong", "the passphrase is wrong"},
		{"two words", "the server does not accept this key"}, // hc's first answer
		{"two words", ""},
	} {
		err := WithKey(context.Background(), hc, "vps", key, false, []byte(c.passphrase))
		if (err == nil) != (c.want == "") || err != nil && !strings.HasPrefix(err.Error(), c.want) {
			t.Fatalf("%q: %v, want %q", c.passphrase, err, c.want)
		}
	}
	if hc.asked != 2 {
		t.Fatalf("hc was asked %d times: a locked key is no login", hc.asked)
	}
	plain := filepath.Join(ssh, "plain")
	keygen(t, plain, "ed25519", "")
	if err := WithKey(context.Background(), states("connected"), "vps", plain, false, nil); err != nil {
		t.Fatalf("a key without a passphrase: %v", err)
	}
}

func TestThePasswordAnswersSSHsQuestionOnly(t *testing.T) {
	const ask = "stty -echo\nask() { printf '%s' \"$1\" > /dev/tty; read -r word < /dev/tty; echo \"$word\" >> \"$dir/got\"; echo; }\n"
	const password = `пароль $x "y" \ z`
	for name, c := range map[string]struct{ body, got, want string }{
		"a password":      {"ask \"me@vps's password: \"\necho 'logged in to vps: connected'", password + "\n", ""},
		"the server asks": {"ask '(me@vps) Password: '", password + "\n", ""},
		"a locked key is passed over": {
			"ask \"Enter passphrase for key '/k': \"\nask \"me@vps's password: \"", "\n" + password + "\n", ""},
		"a wrong password": {
			"ask \"me@vps's password: \"\necho 'Permission denied, please try again.'\nask \"me@vps's password: \"", password + "\n", "the password is wrong"},
		"a server that ends after one": {
			"ask \"me@vps's password: \"\necho 'me@vps: Permission denied (publickey,password).'\nexit 1", password + "\n", "the password is wrong"},
		"a code after it": {
			"ask \"me@vps's password: \"\nask '(me@vps) Verification code: '", password + "\n", `the server asks "(me@vps) Verification code:": log in in a terminal`},
		"an unknown host key": {
			"ask 'Are you sure you want to continue connecting (yes/no/[fingerprint])? '", "", "this computer does not know the server's key: log in in a terminal"},
		"keys only": {
			"echo 'me@vps: Permission denied (publickey).'\necho 'error: logging in to me@vps failed'\necho 'hint: ssh said why, above'\nexit 1", "", "the server takes no password, only: publickey"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, _ := home(t)
			script(t, dir, "hc", ask+c.body)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			err := WithPassword(ctx, states("connected"), "vps", []byte(password))
			if (err == nil) != (c.want == "") || err != nil && err.Error() != c.want {
				t.Fatalf("%v, want %q", err, c.want)
			}
			if got, _ := os.ReadFile(filepath.Join(dir, "got")); string(got) != c.got {
				t.Fatalf("ssh got %q, want %q", got, c.got)
			}
		})
	}
}

func TestALoginThatDoesNotEndIsStopped(t *testing.T) {
	dir, _ := home(t)
	script(t, dir, "hc", "exec sleep 30")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := WithPassword(ctx, states("connected"), "vps", []byte("x"))
	if err == nil || errors.Is(err, ErrTerminal) || time.Since(start) > 5*time.Second {
		t.Fatalf("%v after %s", err, time.Since(start))
	}
}
