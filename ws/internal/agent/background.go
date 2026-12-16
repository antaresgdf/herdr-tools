package agent

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type Background struct {
	ctx         context.Context
	spec        Spec
	dir, prompt string
	flags, env  []string
	Schema      string
}

// Run gives a fresh session tools in dir. The second pass receives a JSON schema.
func Run(ctx context.Context, p Profile, dir, prompt string, env []string, schema string) (string, error) {
	s, _ := Lookup(p.Agent)
	role, run := Writer, s.Writer
	if schema != "" {
		role, run = Reviewer, s.Reviewer
	}
	if err := p.Require(role); err != nil {
		return "", err
	}
	b := Background{ctx: ctx, spec: s, dir: dir, prompt: prompt, env: env, Schema: schema}
	if s.ModelFlags() {
		var err error
		b.flags, err = s.flags(p.Model, p.Effort)
		if err != nil {
			return "", err
		}
	}
	answer, err := run(b)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(answer) == "" {
		return "", fmt.Errorf("%s returned an empty answer", s.Name)
	}
	return answer, nil
}

// Output runs a background pass. A nonzero exit normally reports the last line.
func (b Background) Output(args []string, failure func(stdout string) string) (string, error) {
	cmd := loginShell(b.ctx, append([]string{b.spec.Program}, args...))
	cmd.Dir = b.dir
	cmd.Env = append(cmd.Environ(), b.env...)
	cmd.Stdin = strings.NewReader(b.prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := RunGroup(b.ctx, cmd)
	if b.ctx.Err() != nil {
		return "", fmt.Errorf("%s: %w", b.spec.Name, b.ctx.Err())
	}
	if err != nil {
		var detail string
		if failure != nil {
			detail = failure(stdout.String())
		}
		if detail == "" {
			detail = lastLine(stderr.String(), stdout.String())
		}
		return "", fmt.Errorf("%s failed: %w: %s", b.spec.Name, err, detail)
	}
	return stdout.String(), nil
}

func runClaude(b Background) (string, error) {
	args := slices.Concat([]string{"-p"}, b.spec.botFlags, []string{"--output-format", "json"}, b.flags, flagPairs("--json-schema", b.Schema))
	b.env = append(b.env, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1")
	stdout, err := b.Output(args, func(stdout string) string {
		if _, reported := claudeResult(stdout); reported != nil && reported != errNoResult {
			return reported.Error()
		}
		return ""
	})
	if err != nil {
		return "", err
	}
	answer, err := parseClaude(stdout, b.Schema != "")
	if err != nil {
		return "", fmt.Errorf("%s: %w", b.spec.Name, err)
	}
	return answer, nil
}

func runCodex(b Background) (string, error) {
	tmp, err := os.MkdirTemp(b.dir, ".agent-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	out := filepath.Join(tmp, "answer")
	args := slices.Concat([]string{"--no-daemon"}, noMemories, []string{"exec", codexBypass, "--skip-git-repo-check"}, b.flags)
	for _, pair := range b.env {
		if role, ok := strings.CutPrefix(pair, "HERDR_BOT_BG="); ok {
			args = append(args, codexEnvFlags(map[string]string{"HERDR_BOT_BG": role})...)
		}
	}
	if b.Schema != "" {
		path := filepath.Join(tmp, "schema.json")
		if err := os.WriteFile(path, []byte(b.Schema), 0o600); err != nil {
			return "", err
		}
		args = append(args, "--output-schema", path)
	}
	if _, err := b.Output(append(args, "-o", out, "-"), nil); err != nil {
		return "", err
	}
	data, err := os.ReadFile(out)
	if err != nil {
		return "", fmt.Errorf("%s: %w", b.spec.Name, err)
	}
	return string(data), nil
}
