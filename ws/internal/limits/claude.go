package limits

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ClaudeURL is where Claude Code reads the plan's usage.
const ClaudeURL = "https://api.anthropic.com/api/oauth/usage"

// ClaudeCreds is the part of Claude Code's sign-in this client uses.
type ClaudeCreds struct {
	AccessToken string
	ExpiresAt   time.Time // zero when unknown
	Plan        string    // "pro", "max", ...
	Account     string    // the account's id (.claude.json oauthAccount.accountUuid), "" when unknown
}

// errSignedOut means Claude Code has no sign-in here.
var errSignedOut = errors.New("not signed in")

// Claude reads Claude Code's plan usage.
type Claude struct {
	Client *http.Client
	URL    string
	Creds  func(ctx context.Context) (ClaudeCreds, error)
	// Present tells whether a sign-in is kept here, without reading its secret.
	Present func(ctx context.Context) bool
	Now     func() time.Time
	// OnExpired runs Claude Code's get_usage for the panel only.
	OnExpired func(ctx context.Context, result any) error
}

// NewClaude reads the sign-in where Claude Code keeps it on this system.
func NewClaude(client *http.Client) *Claude {
	return &Claude{Client: client, URL: ClaudeURL, Creds: ReadClaudeCreds, Present: ClaudeSignInPresent, Now: time.Now}
}

func (c *Claude) Name() string { return "claude" }

func (c *Claude) SignedIn(ctx context.Context) bool { return c.Present(ctx) }

// claudeUsage is the part of the usage answer this client shows. limits
// lists every limit of the plan, the ones per model included.
type claudeUsage struct {
	Limits *[]claudeLimit `json:"limits"`
	// Extra usage is paid usage beyond the plan. Its share is worked out from
	// credits used and the monthly limit, which share a unit whatever it is.
	Extra *struct {
		Enabled bool     `json:"is_enabled"`
		Limit   *float64 `json:"monthly_limit"`
		Used    *float64 `json:"used_credits"`
		Reached bool     `json:"spend_limit_reached"`
	} `json:"extra_usage"`
}

type claudeLimit struct {
	Kind     string   `json:"kind"`  // "session", "weekly_all", "weekly_scoped", ...
	Group    string   `json:"group"` // "session", "weekly"
	Percent  *float64 `json:"percent"`
	Precise  *float64 `json:"percent_precise"`
	Severity string   `json:"severity"`
	ResetsAt string   `json:"resets_at"`
	Active   bool     `json:"is_active"`
	Scope    *struct {
		Model *struct {
			ID          *string `json:"id"`
			DisplayName *string `json:"display_name"`
		} `json:"model"`
	} `json:"scope"`
}

func (c *Claude) Fetch(ctx context.Context) Report {
	now := c.Now()
	creds, err := c.Creds(ctx)
	switch {
	case errors.Is(err, errSignedOut):
		return failure("claude", now, CodeSignedOut, errors.New("Claude Code is not signed in here: run claude and log in"))
	case err != nil:
		return failure("claude", now, CodeSignedOut, err)
	case !creds.ExpiresAt.IsZero() && !creds.ExpiresAt.After(now):
		if c.OnExpired != nil {
			return c.renew(ctx, creds)
		}
		r := failure("claude", now, CodeExpired, errors.New("the Claude Code sign-in expired: it renews when claude runs"))
		r.Plan = creds.Plan
		return r
	}
	var u claudeUsage
	headers := map[string]string{"Authorization": "Bearer " + creds.AccessToken, "anthropic-beta": "oauth-2025-04-20"}
	if bad := get(ctx, c.Client, "claude", c.URL, headers, now, &u); bad != nil {
		bad.Plan = creds.Plan
		bad.Account = AccountKey("claude", creds.Account) // a refusal is still of this account
		return *bad
	}
	return u.report(creds, now)
}

// Claude Code owns renewal. Its answer already includes the usage response.
func (c *Claude) renew(ctx context.Context, before ClaudeCreds) Report {
	var reply struct {
		RateLimits *claudeUsage `json:"rate_limits"`
	}
	err := c.OnExpired(ctx, &reply)
	creds, readErr := c.Creds(ctx)
	now := c.Now()
	if readErr != nil {
		return failure("claude", now, CodeSignedOut, readErr)
	}
	code := CodeUnavailable
	switch {
	case creds.Account != before.Account:
		err = errors.New("Claude Code account changed while reading limits")
	case !creds.ExpiresAt.After(now):
		code = CodeExpired
		if err == nil {
			err = errors.New("Claude Code could not renew the expired sign-in")
		}
	case err == nil && reply.RateLimits != nil:
		return reply.RateLimits.report(creds, now)
	case err == nil:
		err = errors.New("Claude Code returned no plan limits")
	}
	r := failure("claude", now, code, err)
	r.Plan, r.Account = creds.Plan, AccountKey("claude", creds.Account)
	return r
}

func (u claudeUsage) report(creds ClaudeCreds, now time.Time) Report {
	if u.Limits == nil {
		r := failure("claude", now, CodeFormat, errors.New("Claude's answer has no list of limits"))
		r.Plan = creds.Plan
		return r
	}
	r := Report{Provider: "claude", Plan: creds.Plan, Account: AccountKey("claude", creds.Account), Windows: []Window{}, FetchedAt: now}
	for _, l := range *u.Limits {
		if w, ok := claudeLimitWindow(l); ok {
			r.Windows = append(r.Windows, w)
		}
	}
	if x := u.Extra; x != nil && x.Enabled && x.Limit != nil && *x.Limit > 0 && x.Used != nil {
		w := Window{Name: "Extra", Group: GroupExtra, UsedPercent: *x.Used / *x.Limit * 100}
		if x.Reached {
			w.Severity = "critical"
		}
		r.Windows = append(r.Windows, w)
	}
	if len(r.Windows) == 0 {
		r := failure("claude", now, CodeFormat, errors.New("Claude reported no limits for this plan"))
		r.Plan = creds.Plan
		return r
	}
	return r
}

// claudeLimitWindow turns one entry of limits into a window: "5h", "7d",
// "7d Fable" for a limit of one model.
func claudeLimitWindow(l claudeLimit) (Window, bool) {
	used := l.Precise
	if used == nil {
		used = l.Percent
	}
	if used == nil {
		return Window{}, false
	}
	w := Window{UsedPercent: *used, Severity: l.Severity, Active: l.Active}
	if l.Scope != nil && l.Scope.Model != nil {
		switch m := l.Scope.Model; {
		case m.DisplayName != nil && *m.DisplayName != "":
			w.Scope = *m.DisplayName
		case m.ID != nil:
			w.Scope = *m.ID
		}
	}
	switch l.Group {
	case GroupSession:
		w.Group, w.WindowMinutes, w.Name = GroupSession, 300, "5h"
	case GroupWeekly:
		w.Group, w.WindowMinutes, w.Name = GroupWeekly, 7*24*60, "7d"
	default:
		w.Group, w.Name = GroupOther, l.Kind
	}
	if w.Scope != "" {
		w.Name += " " + w.Scope
	} else if w.Group == GroupWeekly && l.Kind != "weekly_all" {
		w.Name += " " + strings.TrimPrefix(l.Kind, "weekly_")
	}
	if t, err := time.Parse(time.RFC3339Nano, l.ResetsAt); err == nil {
		w.ResetsAt = &t
	}
	return w, true
}

// claudeFile is Claude Code's credentials document, in the Keychain or on disk.
type claudeFile struct {
	OAuth *struct {
		AccessToken      string `json:"accessToken"`
		ExpiresAt        int64  `json:"expiresAt"` // epoch milliseconds
		SubscriptionType string `json:"subscriptionType"`
	} `json:"claudeAiOauth"`
}

// ParseClaudeCreds reads Claude Code's credentials document.
func ParseClaudeCreds(doc []byte) (ClaudeCreds, error) {
	var f claudeFile
	if err := json.Unmarshal(doc, &f); err != nil {
		return ClaudeCreds{}, fmt.Errorf("cannot read the Claude Code sign-in: %w", err)
	}
	if f.OAuth == nil || f.OAuth.AccessToken == "" {
		return ClaudeCreds{}, errSignedOut
	}
	c := ClaudeCreds{AccessToken: f.OAuth.AccessToken, Plan: f.OAuth.SubscriptionType}
	if f.OAuth.ExpiresAt > 0 {
		c.ExpiresAt = time.UnixMilli(f.OAuth.ExpiresAt)
	}
	return c, nil
}

// claudeConfigDir is where Claude Code keeps its settings: CLAUDE_CONFIG_DIR or ~/.claude.
func claudeConfigDir() (dir string, custom bool, err error) {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d, true, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false, err
	}
	return filepath.Join(home, ".claude"), false, nil
}

// KeychainService is the Keychain item Claude Code keeps its sign-in in. A
// custom config folder gets an item of its own, named after the folder.
func KeychainService(configDir string, custom bool) string {
	if !custom {
		return "Claude Code-credentials"
	}
	sum := sha256.Sum256([]byte(configDir))
	return "Claude Code-credentials-" + hex.EncodeToString(sum[:])[:8]
}

// ClaudeSignInPresent tells whether Claude Code keeps a sign-in here: the
// Keychain item on macOS, asked for without its secret, so the Keychain does
// not ask the person; .credentials.json elsewhere.
func ClaudeSignInPresent(ctx context.Context) bool {
	dir, custom, err := claudeConfigDir()
	if err != nil {
		return false
	}
	if runtime.GOOS == "darwin" {
		return exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password",
			"-s", KeychainService(dir, custom), "-a", os.Getenv("USER")).Run() == nil
	}
	_, err = os.Stat(filepath.Join(dir, ".credentials.json"))
	return err == nil
}

// ReadClaudeCreds reads the sign-in where Claude Code keeps it: the Keychain
// on macOS, .credentials.json in its config folder elsewhere.
func ReadClaudeCreds(ctx context.Context) (ClaudeCreds, error) {
	dir, custom, err := claudeConfigDir()
	if err != nil {
		return ClaudeCreds{}, err
	}
	c, err := readClaudeSignIn(ctx, dir, custom)
	if err == nil {
		c.Account = claudeAccount(dir, custom)
	}
	return c, err
}

// claudeAccount reads the signed-in account's id from Claude Code's settings
// file: .claude.json in the home folder, or in CLAUDE_CONFIG_DIR when set.
func claudeAccount(dir string, custom bool) string {
	path := filepath.Join(filepath.Dir(dir), ".claude.json")
	if custom {
		path = filepath.Join(dir, ".claude.json")
	}
	doc, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var f struct {
		OAuthAccount *struct {
			AccountUUID string `json:"accountUuid"`
		} `json:"oauthAccount"`
	}
	if json.Unmarshal(doc, &f) != nil || f.OAuthAccount == nil {
		return ""
	}
	return f.OAuthAccount.AccountUUID
}

func readClaudeSignIn(ctx context.Context, dir string, custom bool) (ClaudeCreds, error) {
	if runtime.GOOS == "darwin" {
		user := os.Getenv("USER")
		out, err := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password",
			"-s", KeychainService(dir, custom), "-a", user, "-w").Output()
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 44 { // errSecItemNotFound
			return ClaudeCreds{}, errSignedOut
		}
		if err != nil {
			return ClaudeCreds{}, fmt.Errorf("cannot read the Claude Code sign-in from the Keychain: %w", err)
		}
		return ParseClaudeCreds([]byte(strings.TrimSpace(string(out))))
	}
	doc, err := os.ReadFile(filepath.Join(dir, ".credentials.json"))
	if errors.Is(err, os.ErrNotExist) {
		return ClaudeCreds{}, errSignedOut
	}
	if err != nil {
		return ClaudeCreds{}, err
	}
	return ParseClaudeCreds(doc)
}
