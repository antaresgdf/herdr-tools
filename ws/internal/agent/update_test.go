package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// updateAgents puts only claude and codex on PATH: each prints its help and
// version, records an update in $WS_TEST_LOG, and "wait" keeps it running.
func updateAgents(t *testing.T) (bin, log string) {
	t.Helper()
	bin = t.TempDir()
	for _, name := range []string{"claude", "codex"} {
		body := "#!/bin/sh\ncase \"$*\" in\n" +
			"  --help) echo \"$WS_TEST_HELP\" ;;\n" +
			"  \"exec --help\") echo \"$WS_TEST_HELP\" ;;\n" +
			"  --version) echo \"" + name + " 1.2.3\" ;;\n" +
			"  update) echo \"" + name + " updated\" >> \"$WS_TEST_LOG\"; echo done ;;\n" +
			"  wait) sleep 30 ;;\n" +
			"esac\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("SHELL", "/bin/sh")
	log = filepath.Join(t.TempDir(), "log")
	t.Setenv("WS_TEST_LOG", log)
	return bin, log
}

func TestFactsSayWhatIsInstalledWhatLacksFlagsAndWhatRuns(t *testing.T) {
	bin, _ := updateAgents(t)
	var every []string
	for _, s := range Registry {
		for _, h := range s.help {
			every = append(every, h.needs...)
		}
	}
	t.Setenv("WS_TEST_HELP", strings.Join(every, " "))
	ctx := context.Background()
	facts, err := Facts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]Fact{}
	for _, f := range facts {
		byKey[f.Key] = f
	}
	if f := byKey["claude"]; !f.Installed || f.Version != "claude 1.2.3" || len(f.Missing) > 0 || f.Running || !f.Updatable {
		t.Fatalf("claude: %+v", f)
	}
	if f := byKey["pi"]; f.Installed || f.Updatable {
		t.Fatalf("pi is not on PATH and has no update command: %+v", f)
	}

	t.Setenv("WS_TEST_HELP", "--model")
	wait := exec.Command(filepath.Join(bin, "codex"), "wait")
	if err := wait.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wait.Process.Kill(); _ = wait.Wait() })
	facts, err = Facts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range facts {
		if f.Key == "codex" && (!f.Running || !strings.Contains(strings.Join(f.Missing, " "), "--no-daemon")) {
			t.Fatalf("codex runs and lacks --no-daemon: %+v", f)
		}
		if f.Key == "claude" && f.Running {
			t.Fatal("only codex runs")
		}
	}
}

func TestUpdateRunsTheAgentsOwnCommandOnlyWhileItDoesNotRun(t *testing.T) {
	bin, log := updateAgents(t)
	ctx := context.Background()
	codex, _ := Lookup("codex")
	wait := exec.Command(filepath.Join(bin, "codex"), "wait")
	if err := wait.Start(); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := codex.Update(ctx, &out); err == nil || !strings.Contains(err.Error(), "runs on this machine") {
		t.Fatalf("a running agent is left alone: %v", err)
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("nothing was updated")
	}
	_ = wait.Process.Kill()
	_ = wait.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for running, _ := codex.Running(ctx); running && time.Now().Before(deadline); running, _ = codex.Running(ctx) {
		time.Sleep(50 * time.Millisecond)
	}
	if err := codex.Update(ctx, &out); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(log); string(got) != "codex updated\n" || !strings.Contains(out.String(), "done") {
		t.Fatalf("log %q, output %q", got, out.String())
	}
	pi, _ := Lookup("pi")
	if err := pi.Update(ctx, &out); err == nil || !strings.Contains(err.Error(), "no update command") {
		t.Fatalf("pi: %v", err)
	}
}
