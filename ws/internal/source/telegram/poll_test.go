package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

const testToken = "777:fake-secret"

func TestStart(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Offset, Timeout int
			Allowed         []string `json:"allowed_updates"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Offset != 5 || body.Timeout != 50 ||
			!slices.Equal(body.Allowed, []string{"message", "callback_query"}) || r.URL.Path != "/bot"+testToken+"/getUpdates" {
			t.Error("invalid getUpdates request", err, body)
		}
		io.WriteString(w, `{"ok":true,"result":[
			{"update_id":5,"message":{"date":15,"text":"/start","from":{"id":1},"chat":{"type":"group","id":2}}},
			{"update_id":6,"edited_message":{"text":"/start"}},
			{"update_id":9,"message":{"date":8,"text":"/start","from":{"id":3},"chat":{"type":"private","id":4}}},
			{"update_id":11,"message":{"date":14,"text":"/start","from":{"id":5100000001,"first_name":"Anna"},"chat":{"type":"private","id":8200000002}}},
			{"update_id":14,"message":{"date":16,"text":"please help","from":{"id":5100000001},"chat":{"type":"private","id":8200000002}}},
			{"update_id":15,"callback_query":{}}
		]}`)
	}))
	defer server.Close()
	s := State{Offset: 5, LastAt: time.Now(), Backoff: 8, Source: Source{Status: "conflict", Message: "retry", RetryAt: time.Now()}}
	updates := Client{server.URL + "/bot" + testToken + "/"}.Poll(t.Context(), &s, time.Unix(10, 0), time.Now)
	s.Register(updates, time.Unix(10, 0))
	if s.Offset != 16 || s.Request != (Request{5100000001, 8200000002, "Anna", time.Unix(14, 0)}) ||
		s.Source != (Source{Status: "ok"}) || s.LastAt.IsZero() || s.Backoff != 0 {
		t.Fatal(s)
	}
}

func TestConflict(t *testing.T) {
	for _, tc := range []struct {
		hook, hint string
		wait       time.Duration
	}{
		{`{"ok":true,"result":{"url":"https://secret/"}}`, "Remove", 5 * time.Minute},
		{`{"ok":true,"result":{"url":""}}`, "may be polling", 5 * time.Minute},
		{`{"ok":false,"error_code":401}`, "Check", 5 * time.Minute},
		{`{"ok":false,"error_code":429,"parameters":{"retry_after":1200}}`, "Check", 20 * time.Minute},
	} {
		t.Run(tc.hint, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch strings.TrimPrefix(r.URL.Path, "/bot"+testToken+"/") {
				case "getUpdates":
					w.WriteHeader(409)
					fmt.Fprintf(w, `{"ok":false,"error_code":409,"description":%q}`, testToken)
				case "getWebhookInfo":
					io.WriteString(w, tc.hook)
				default:
					t.Error("unexpected Telegram call")
				}
			}))
			defer server.Close()
			now := time.Now()
			s := State{Offset: 33}
			Client{server.URL + "/bot" + testToken + "/"}.Poll(t.Context(), &s, now, func() time.Time { return now })
			data, _ := json.Marshal(s)
			if s.Status != "conflict" || s.RetryAt.Sub(now) != tc.wait || !strings.Contains(s.Message, tc.hint) ||
				strings.Contains(string(data), "secret") || s.Offset != 33 {
				t.Fatal("wrong or unsafe conflict diagnosis")
			}
		})
	}
}

func TestLatestPrivateStart(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"ok":true,"result":[
			{"update_id":10,"message":{"date":9,"text":"/start","from":{"id":30},"chat":{"type":"private","id":30}}},
			{"update_id":11,"message":{"date":9,"text":"help","from":{"id":21},"chat":{"type":"private","id":20}}},
			{"update_id":12,"message":{"date":9,"text":"/start","from":{"id":21},"chat":{"type":"private","id":20}}},
			{"update_id":13,"message":{"date":9,"text":"/start","from":{"id":31},"chat":{"type":"group","id":32}}}
		]}`)
	}))
	defer server.Close()
	var s State
	updates := Client{server.URL + "/"}.Poll(t.Context(), &s, time.Unix(8, 0), time.Now)
	s.Register(updates, time.Unix(8, 0))
	if s.Request.User != 21 || s.Offset != 14 {
		t.Fatal(s)
	}
}

func TestRetryAndSafeErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		fmt.Fprintf(w, `{"error_code":429,"description":%q,"parameters":{"retry_after":450}}`, testToken)
	}))
	c := Client{server.URL + "/bot" + testToken + "/"}
	_, err := c.GetMe(t.Context())
	server.Close()
	api, ok := errors.AsType[*APIError](err)
	if !ok || strings.Contains(err.Error(), testToken) {
		t.Fatal("unsafe API failure")
	}
	if status, delay := api.TelegramError(); status != 429 || delay != 450*time.Second {
		t.Fatal(status, delay)
	}
	now := time.Now()
	var s State
	s.Failed(now, err)
	if s.RetryAt.Sub(now) != 450*time.Second {
		t.Fatal(s)
	}
	s = State{Offset: 12}
	for _, sec := range []int{1, 2, 4, 8, 16, 32, 64, 128, 256, 300, 300} {
		c.Poll(t.Context(), &s, now, func() time.Time { return now })
		if s.RetryAt.Sub(now) != time.Duration(sec)*time.Second || s.Offset != 12 || s.Status != "error" || strings.Contains(s.Message, testToken) {
			t.Fatal("unsafe network error or wrong backoff", sec)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.GetMe(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("missing cancellation")
	}
	if _, err := (Client{"\n" + testToken}).GetMe(t.Context()); err == nil || strings.Contains(err.Error(), testToken) {
		t.Fatal("unsafe request error")
	}
}
