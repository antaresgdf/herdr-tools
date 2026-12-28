package limits

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func claudeAt(url string, creds ClaudeCreds, err error) *Claude {
	return &Claude{Client: http.DefaultClient, URL: url, Now: func() time.Time { return now },
		Creds: func(context.Context) (ClaudeCreds, error) { return creds, err }}
}

func codexAt(url string, creds CodexCreds, err error) *Codex {
	return &Codex{Client: http.DefaultClient, URL: url, Now: func() time.Time { return now },
		Creds: func() (CodexCreds, error) { return creds, err }}
}

func serve(t *testing.T, check func(*http.Request), status int, header map[string]string, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if check != nil {
			check(r)
		}
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestClaudeReadsEveryLimit(t *testing.T) {
	body := `{"five_hour":{"utilization":13},"seven_day":{"utilization":8},"limits":[
	{"kind":"session","group":"session","percent":14,"percent_precise":13.2,"severity":"normal","resets_at":"2026-12-10T14:20:00.382547+00:00","scope":null,"is_active":true},
	{"kind":"weekly_all","group":"weekly","percent":8,"percent_precise":7.5,"severity":"normal","resets_at":"2026-12-13T04:00:00+00:00","scope":null,"is_active":false},
	{"kind":"weekly_scoped","group":"weekly","percent":71,"severity":"warning","resets_at":"2026-12-13T04:00:00+00:00","scope":{"model":{"id":null,"display_name":"Fable"},"surface":null},"is_active":false},
	{"kind":"weekly_cowork","group":"weekly","percent":2,"resets_at":"","scope":null},
	{"kind":"monthly","group":"monthly","percent":null}],
	"extra_usage":{"is_enabled":true,"monthly_limit":5000,"used_credits":2000,"utilization":0.4,"spend_limit_reached":false}}`
	url := serve(t, func(r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("anthropic-beta"); got != "oauth-2025-04-20" {
			t.Errorf("anthropic-beta = %q", got)
		}
	}, 200, nil, body)
	r := claudeAt(url, ClaudeCreds{AccessToken: "tok", ExpiresAt: now.Add(time.Hour), Plan: "max"}, nil).Fetch(context.Background())
	if r.Code != "" {
		t.Fatalf("code %q: %s", r.Code, r.Error)
	}
	var names []string
	for _, w := range r.Windows {
		names = append(names, w.Name)
	}
	if got := strings.Join(names, ","); got != "5h,7d,7d Fable,7d cowork,Extra" {
		t.Fatalf("windows = %s", got)
	}
	s := r.Windows[0]
	if s.Group != GroupSession || s.UsedPercent != 13.2 || s.WindowMinutes != 300 || !s.Active || s.ResetsAt == nil || s.ResetsAt.Hour() != 14 {
		t.Errorf("session = %+v", s)
	}
	f := r.Windows[2]
	if f.Group != GroupWeekly || f.Scope != "Fable" || f.UsedPercent != 71 || f.Severity != "warning" || f.WindowMinutes != 7*24*60 {
		t.Errorf("fable = %+v", f)
	}
	if c := r.Windows[3]; c.ResetsAt != nil || c.Group != GroupWeekly {
		t.Errorf("cowork = %+v", c)
	}
	if x := r.Windows[4]; x.Group != GroupExtra || x.UsedPercent != 40 || x.WindowMinutes != 0 {
		t.Errorf("extra = %+v", x)
	}
}

func TestExtraUsageNeedsItsLimit(t *testing.T) {
	body := `{"limits":[{"kind":"session","group":"session","percent":5}],"extra_usage":{"is_enabled":true,"monthly_limit":null,"used_credits":12,"utilization":40}}`
	r := claudeAt(serve(t, nil, 200, nil, body), ClaudeCreds{AccessToken: "tok"}, nil).Fetch(context.Background())
	if len(r.Windows) != 1 || r.Windows[0].Name != "5h" {
		t.Fatalf("windows = %+v", r.Windows)
	}
}

func TestClaudeWithoutLimitsListIsAFormatError(t *testing.T) {
	url := serve(t, nil, 200, nil, `{"five_hour":{"utilization":9},"seven_day":{"utilization":7}}`)
	r := claudeAt(url, ClaudeCreds{AccessToken: "tok", Plan: "pro"}, nil).Fetch(context.Background())
	if r.Code != CodeFormat || r.Plan != "pro" {
		t.Fatalf("report = %+v", r)
	}
}

func TestClaudeExpiredSignInIsNotSent(t *testing.T) {
	url := serve(t, func(*http.Request) { t.Error("an expired token must not be sent") }, 200, nil, "{}")
	r := claudeAt(url, ClaudeCreds{AccessToken: "tok", ExpiresAt: now.Add(-time.Minute), Plan: "pro"}, nil).Fetch(context.Background())
	if r.Code != CodeExpired || r.Plan != "pro" {
		t.Fatalf("report = %+v", r)
	}
}

func TestClaudePanelRenewsOnceAndUsesTheReturnedLimits(t *testing.T) {
	url := serve(t, func(*http.Request) { t.Error("unexpected second usage request") }, 200, nil, "{}")
	before := ClaudeCreds{AccessToken: "old", ExpiresAt: now, Plan: "pro", Account: "a"}
	after := ClaudeCreds{AccessToken: "new", ExpiresAt: now.Add(time.Hour), Plan: "max", Account: "a"}
	usage := `{"rate_limits":{"limits":[{"group":"session","percent":14,"percent_precise":13.2}]}}`
	for _, tc := range []struct {
		name, reply, code string
		creds             ClaudeCreds
		callErr, readErr  error
	}{
		{"renewed", usage, "", after, nil, nil},
		{"still expired", usage, CodeExpired, before, nil, nil},
		{"timed out", "", CodeExpired, before, context.DeadlineExceeded, nil},
		{"unavailable", `{"rate_limits":null}`, CodeUnavailable, after, nil, nil},
		{"switched", usage, CodeUnavailable, ClaudeCreds{Account: "b", ExpiresAt: after.ExpiresAt}, nil, nil},
		{"signed out", usage, CodeSignedOut, ClaudeCreds{}, nil, errSignedOut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := claudeAt(url, before, nil)
			calls := 0
			c.OnExpired = func(_ context.Context, result any) error {
				calls++
				c.Creds = func(context.Context) (ClaudeCreds, error) { return tc.creds, tc.readErr }
				if tc.callErr != nil {
					return tc.callErr
				}
				return json.Unmarshal([]byte(tc.reply), result)
			}
			r := c.Fetch(t.Context())
			if calls != 1 || r.Code != tc.code || r.Account != AccountKey("claude", tc.creds.Account) || r.Plan != tc.creds.Plan {
				t.Fatalf("calls = %d, report = %+v", calls, r)
			}
			if tc.code == "" {
				if len(r.Windows) != 1 || r.Windows[0].UsedPercent != 13.2 {
					t.Fatalf("windows = %+v", r.Windows)
				}
			} else if len(r.Windows) != 0 {
				t.Fatalf("used unverified limits: %+v", r)
			}
		})
	}
}

func TestOnlyExpiredPanelSignInsStartClaude(t *testing.T) {
	if p, _ := ForBot("claude"); p.(*Claude).OnExpired != nil {
		t.Fatal("bot checks must not start Claude Code")
	}
	for _, status := range []int{200, 401, 403, 429} {
		url := serve(t, nil, status, nil, `{"limits":[{"group":"session","percent":1}]}`)
		c := claudeAt(url, ClaudeCreds{AccessToken: "valid", ExpiresAt: now.Add(time.Hour)}, nil)
		c.OnExpired = func(context.Context, any) error { t.Fatal("unexpected renewal"); return nil }
		c.Fetch(t.Context())
	}
}

func TestClaudeSignedOut(t *testing.T) {
	r := claudeAt("http://unused", ClaudeCreds{}, errSignedOut).Fetch(context.Background())
	if r.Code != CodeSignedOut || len(r.Windows) != 0 {
		t.Fatalf("report = %+v", r)
	}
}

func TestRateLimitedKeepsRetryAfter(t *testing.T) {
	url := serve(t, nil, 429, map[string]string{"Retry-After": "120"}, `{"error":{"message":"slow down"}}`)
	r := claudeAt(url, ClaudeCreds{AccessToken: "tok", Account: "u-1"}, nil).Fetch(context.Background())
	if r.Code != CodeRateLimited || r.RetryAfter != 120 {
		t.Fatalf("report = %+v", r)
	}
	if r.Account != AccountKey("claude", "u-1") {
		t.Errorf("a refusal is still of the account: %q", r.Account)
	}
	if r.Error == "" || !strings.Contains(r.Error, "slow down") {
		t.Errorf("error = %q", r.Error)
	}
}

func TestUnauthorized(t *testing.T) {
	url := serve(t, nil, 401, nil, `{"error":"bad token"}`)
	r := codexAt(url, CodexCreds{AccessToken: "tok", AccountID: "acc"}, nil).Fetch(context.Background())
	if r.Code != CodeAuth {
		t.Fatalf("report = %+v", r)
	}
}

func TestCodexReadsWindows(t *testing.T) {
	body := `{"plan_type":"plus","rate_limit":{"primary_window":{"used_percent":41,"limit_window_seconds":18000,"reset_at":1797503270},
	"secondary_window":{"used_percent":12.5,"limit_window_seconds":604800,"reset_at":0}}}`
	url := serve(t, func(r *http.Request) {
		if r.Header.Get("ChatGPT-Account-Id") != "acc" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("headers = %v", r.Header)
		}
	}, 200, nil, body)
	r := codexAt(url, CodexCreds{AccessToken: "tok", AccountID: "acc"}, nil).Fetch(context.Background())
	if r.Code != "" || r.Plan != "plus" || len(r.Windows) != 2 {
		t.Fatalf("report = %+v", r)
	}
	if r.Account != AccountKey("codex", "acc") {
		t.Errorf("account = %q", r.Account)
	}
	if w := r.Windows[0]; w.Name != "5h" || w.Group != GroupSession || w.UsedPercent != 41 || w.ResetsAt == nil || w.ResetsAt.Unix() != 1797503270 {
		t.Errorf("primary = %+v", w)
	}
	if w := r.Windows[1]; w.Name != "7d" || w.Group != GroupWeekly || w.ResetsAt != nil {
		t.Errorf("secondary = %+v", w)
	}
}

func TestCodexWithoutWindowsIsAFormatError(t *testing.T) {
	url := serve(t, nil, 200, nil, `{"plan_type":"free","rate_limit":{"primary_window":null,"secondary_window":null}}`)
	r := codexAt(url, CodexCreds{AccessToken: "tok"}, nil).Fetch(context.Background())
	if r.Code != CodeFormat {
		t.Fatalf("report = %+v", r)
	}
}

func TestParseCodexCreds(t *testing.T) {
	c, err := ParseCodexCreds([]byte(`{"tokens":{"access_token":"a","account_id":"b"}}`))
	if err != nil || c.AccessToken != "a" || c.AccountID != "b" {
		t.Fatalf("creds = %+v, %v", c, err)
	}
	if _, err := ParseCodexCreds([]byte(`{"OPENAI_API_KEY":"sk-x","tokens":null}`)); !errors.Is(err, errAPIKey) {
		t.Errorf("api key: %v", err)
	}
	if _, err := ParseCodexCreds([]byte(`{}`)); !errors.Is(err, errSignedOut) {
		t.Errorf("empty: %v", err)
	}
}

func TestParseClaudeCreds(t *testing.T) {
	c, err := ParseClaudeCreds([]byte(`{"claudeAiOauth":{"accessToken":"a","expiresAt":1796914096062,"subscriptionType":"max"}}`))
	if err != nil || c.AccessToken != "a" || c.Plan != "max" || c.ExpiresAt.UnixMilli() != 1796914096062 {
		t.Fatalf("creds = %+v, %v", c, err)
	}
	if _, err := ParseClaudeCreds([]byte(`{}`)); !errors.Is(err, errSignedOut) {
		t.Errorf("empty: %v", err)
	}
}

func TestKeychainService(t *testing.T) {
	if got := KeychainService("/x", false); got != "Claude Code-credentials" {
		t.Errorf("default = %q", got)
	}
	got := KeychainService("/Users/me/.claude-work", true)
	if len(got) != len("Claude Code-credentials-")+8 {
		t.Errorf("custom = %q", got)
	}
}

func TestWindowName(t *testing.T) {
	for minutes, want := range map[int]string{300: "5h", 10080: "7d", 90: "90m", 43200: "30d", 0: "?"} {
		if got := windowName(minutes); got != want {
			t.Errorf("windowName(%d) = %q, want %q", minutes, got, want)
		}
	}
}

func TestFetchKeepsOrder(t *testing.T) {
	a := claudeAt("http://unused", ClaudeCreds{}, errSignedOut)
	b := codexAt("http://unused", CodexCreds{}, errSignedOut)
	got := Fetch(context.Background(), []Provider{b, a})
	if got[0].Provider != "codex" || got[1].Provider != "claude" {
		t.Fatalf("order = %s, %s", got[0].Provider, got[1].Provider)
	}
}

func TestAllProvidersHaveDistinctNames(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range All(http.DefaultClient) {
		if seen[p.Name()] {
			t.Errorf("%s twice", p.Name())
		}
		seen[p.Name()] = true
	}
	for _, name := range []string{"claude", "codex", "opencode"} {
		if p, ok := Lookup(All(http.DefaultClient), name); !ok || p.Name() != name {
			t.Errorf("Lookup(%q) = %v, %v", name, p, ok)
		}
	}
	if _, ok := Lookup(All(http.DefaultClient), "gemini"); ok {
		t.Error("gemini has no provider")
	}
}

func TestDetectKeepsOrder(t *testing.T) {
	claude := claudeAt("http://unused", ClaudeCreds{}, nil)
	claude.Present = func(context.Context) bool { return true }
	apiKey := codexAt("http://unused", CodexCreds{}, errAPIKey)
	got := Detect(context.Background(), []Provider{apiKey, claude})
	want := []Detection{{Provider: "codex", SignedIn: false}, {Provider: "claude", SignedIn: true}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("detect = %+v", got)
	}
}
