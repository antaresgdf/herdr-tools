// Package machinelogin logs hc in to a machine again for the mods' dialog: it
// looks at what this computer can log in with, then uses the key or the
// password the person gave. hc signs in with ssh, so everything here asks or
// answers ssh; the person's ssh configuration holds as it does for hc.
package machinelogin

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"herdr-tools/ws/internal/gitssh"
	"herdr-tools/ws/internal/hcx"
)

// Connector is what this package needs of hc (hcx.Client).
type Connector interface {
	ConnectMachine(ctx context.Context, name string) (hcx.Machine, error)
}

// The states of a Check.
const (
	Connected   = "connected"   // hc is in: the keys here were enough
	NeedsLogin  = "login"       // the server answers and wants a key or a password
	HostKey     = "host_key"    // the server's own key is new or has changed: a person decides
	Unreachable = "unreachable" // no answer, or hc there does not run
	Command     = "command"     // reached with a command (--via), which signs in its own way
)

// Check is what the dialog needs to offer the ways to log in.
type Check struct {
	State string `json:"state"`
	Why   string `json:"why,omitempty"`
	User  string `json:"user,omitempty"`
	Host  string `json:"host,omitempty"`
	// Methods are the server's: publickey, password, keyboard-interactive.
	Methods []string `json:"methods"`
	Keys    []Key    `json:"keys"`
	// Keychain: a passphrase can be kept in the macOS Keychain.
	Keychain bool `json:"keychain"`
}

// Key is a private key file of this computer.
type Key struct {
	Path    string `json:"path"`
	Type    string `json:"type,omitempty"`
	Comment string `json:"comment,omitempty"`
	Locked  bool   `json:"locked"` // it has a passphrase
	Agent   bool   `json:"agent"`  // the SSH agent has it
	// Server is what the server said of it: accepted, refused, or "" when ssh did not offer it.
	Server string `json:"server,omitempty"`

	fingerprint string
}

// Look connects the machine if the keys here are enough, and otherwise says
// what could be used. It asks the person nothing.
func Look(ctx context.Context, hc Connector, machine string) (Check, error) {
	none := Check{Methods: []string{}, Keys: []Key{}, Keychain: runtime.GOOS == "darwin"}
	m, err := hc.ConnectMachine(ctx, machine)
	if err != nil {
		return none, err
	}
	c := none
	if m.State == "connected" {
		c.State = Connected
		return c, nil
	}
	if m.Via {
		c.State, c.Why = Command, m.Why
		return c, nil
	}
	dest := destination(m.Target)
	p := probe(ctx, dest)
	c.State, c.Why, c.Methods = p.state, p.why, p.methods
	if m.State == "unreachable" && c.State == NeedsLogin && p.in {
		c.State = Unreachable // ssh gets in: what fails is behind it
	}
	if c.State == Unreachable && m.Why != "" {
		c.Why = m.Why
	}
	conf := config(ctx, dest)
	c.User, c.Host = conf.user, conf.host
	if c.State == NeedsLogin {
		c.Keys = keys(ctx, conf.identities, p)
	}
	return c, nil
}

var withPort = regexp.MustCompile(`^(.*@)?(\[[^\]]+\]|[^:]+):(\d+)$`)

// destination are ssh's arguments for an hc target: user@host, user@host:port
// or a Host of the ssh configuration.
func destination(target string) []string {
	if m := withPort.FindStringSubmatch(target); m != nil {
		return []string{"-p", m[3], "--", m[1] + strings.Trim(m[2], "[]")}
	}
	return []string{"--", target}
}

type configuration struct {
	user, host string
	identities []string
}

// config is what ssh makes of its configuration files for dest.
func config(ctx context.Context, dest []string) configuration {
	out, _ := exec.CommandContext(ctx, "ssh", append([]string{"-G"}, dest...)...).Output()
	var c configuration
	for line := range strings.Lines(string(out)) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch name {
		case "user":
			c.user = value
		case "hostname":
			c.host = value
		case "identityfile":
			c.identities = append(c.identities, value)
		}
	}
	return c
}

type probed struct {
	state, why string
	in         bool // ssh signed in
	methods    []string
	accepted   []string // fingerprints
	offered    []string
}

var (
	fingerprint = regexp.MustCompile(`SHA256:[A-Za-z0-9+/]+`)
	canContinue = regexp.MustCompile(`(?m)^debug1: Authentications that can continue: (\S+)`)
	denied      = regexp.MustCompile(`(?m)Permission denied \(([^)]+)\)`)
)

const offering = "debug1: Offering public key: "

// probe signs in with ssh the way hc does, without a question, and reads from
// ssh -v what the server takes and which keys it accepts: one it accepts and
// ssh cannot use is a key whose passphrase is missing.
func probe(ctx context.Context, dest []string) probed {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// Its own connection: a ControlMaster of the person's would hide the login.
	args := append([]string{"-v", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ControlMaster=no", "-o", "ControlPath=none"}, dest...)
	cmd := exec.CommandContext(ctx, "ssh", append(args, "exit")...)
	var said bytes.Buffer
	cmd.Stderr = &said
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	return readProbe(said.String(), err == nil)
}

func readProbe(said string, ok bool) probed {
	p := probed{state: Unreachable, methods: []string{}}
	var last string
	for line := range strings.Lines(said) {
		line = strings.TrimSpace(line)
		if key, found := strings.CutPrefix(line, gitssh.Accepted); found {
			p.accepted = append(p.accepted, fingerprint.FindString(key))
		} else if key, found := strings.CutPrefix(line, offering); found {
			p.offered = append(p.offered, fingerprint.FindString(key))
		}
		if strings.HasPrefix(line, "Authenticated to ") {
			p.in = true
		}
		if line != "" && !gitssh.Verbose(line) {
			last = line
		}
	}
	for _, found := range [][]string{canContinue.FindStringSubmatch(said), denied.FindStringSubmatch(said)} {
		if found != nil && len(p.methods) == 0 {
			p.methods = strings.Split(found[1], ",")
		}
	}
	switch {
	case strings.Contains(said, "Host key verification failed"):
		p.state = HostKey
		p.why = "this computer does not know the server's key"
		if strings.Contains(said, "REMOTE HOST IDENTIFICATION HAS CHANGED") {
			p.why = "the server's key is not the one this computer knows: the server was reinstalled, or another one answers"
		}
	case ok || p.in || len(p.methods) > 0:
		p.state = NeedsLogin
	default:
		p.why = last
	}
	return p
}

// keys are the private keys ssh would use for the machine, then the others in ~/.ssh.
func keys(ctx context.Context, identities []string, p probed) []Key {
	home, err := os.UserHomeDir()
	if err != nil {
		return []Key{}
	}
	var paths []string
	for _, f := range identities {
		if rest, ok := strings.CutPrefix(f, "~/"); ok {
			f = filepath.Join(home, rest)
		}
		paths = append(paths, f)
	}
	entries, _ := os.ReadDir(filepath.Join(home, ".ssh")) // sorted
	for _, e := range entries {
		paths = append(paths, filepath.Join(home, ".ssh", e.Name()))
	}
	agent, _ := exec.CommandContext(ctx, "ssh-add", "-l").Output() // fails without an agent or keys in it
	inAgent := fingerprint.FindAllString(string(agent), -1)
	found := []Key{}
	for _, path := range paths {
		if slices.ContainsFunc(found, func(k Key) bool { return k.Path == path }) || !privateKey(path) {
			continue
		}
		k := describe(ctx, path)
		if k.fingerprint != "" {
			k.Agent = slices.Contains(inAgent, k.fingerprint)
			if slices.Contains(p.accepted, k.fingerprint) {
				k.Server = "accepted"
			} else if slices.Contains(p.offered, k.fingerprint) {
				k.Server = "refused"
			}
		}
		found = append(found, k)
	}
	return found
}

// privateKey reads the first line only: a key's header.
func privateKey(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 64)
	n, _ := f.Read(head)
	line, _, _ := bytes.Cut(head[:n], []byte("\n"))
	return bytes.HasPrefix(line, []byte("-----BEGIN ")) && bytes.Contains(line, []byte("PRIVATE KEY-----"))
}

var described = regexp.MustCompile(`^\d+ (SHA256:\S+) (.*) \((.+)\)$`)

func describe(ctx context.Context, path string) Key {
	k := Key{Path: path}
	// The public part: in the file itself, or in the .pub beside an old PEM one.
	if out, err := exec.CommandContext(ctx, "ssh-keygen", "-l", "-f", path).Output(); err == nil {
		if m := described.FindStringSubmatch(strings.TrimSpace(string(out))); m != nil {
			k.fingerprint, k.Type = m[1], m[3]
			if m[2] != "no comment" {
				k.Comment = m[2]
			}
		}
	}
	// Opening it with an empty passphrase fails for that reason only when it has one.
	out, err := exec.CommandContext(ctx, "ssh-keygen", "-y", "-P", "", "-f", path).CombinedOutput()
	k.Locked = err != nil && strings.Contains(string(out), "passphrase")
	return k
}
