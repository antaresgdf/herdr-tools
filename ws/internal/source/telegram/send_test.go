package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The test server returns just the result passed back by Caller.
type sendHTTP string

func (base sendHTTP) Call(ctx context.Context, method, contentType string, body io.Reader, result any) error {
	req, err := http.NewRequestWithContext(ctx, "POST", string(base)+"/"+method, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(result)
}

func TestSendMessage(t *testing.T) {
	options := []string{"A & B", strings.Repeat("💡", 80)}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sendMessage" || r.Header.Get("Content-Type") != "application/json" {
			t.Error(r.URL, r.Header)
		}
		var got map[string]any
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		want := map[string]any{
			"chat_id": float64(1234567890123), "parse_mode": "HTML", "text": "<b>🐾 &amp;</b>",
			"reply_parameters": map[string]any{"message_id": float64(14)},
			"reply_markup": map[string]any{"inline_keyboard": []any{
				[]any{map[string]any{"text": options[0], "callback_data": "0"}},
				[]any{map[string]any{"text": options[1], "callback_data": "1"}},
			}},
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("sendMessage: %#v", got)
		}
		fmt.Fprint(w, `{"message_id":17}`)
	}))
	defer s.Close()
	id, err := SendMessage(t.Context(), sendHTTP(s.URL), 1234567890123, 14, Format("**🐾 &**")[0], options)
	if err != nil || id != 17 {
		t.Fatal(id, err)
	}
}

func TestSendDocumentLimit(t *testing.T) {
	const size = 50 << 20
	path := filepath.Join(t.TempDir(), "отчёт 1.bin")
	if err := os.WriteFile(path, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sendDocument" {
			t.Error(r.URL)
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Error(err)
			return
		}
		fields := map[string]string{}
		for {
			p, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Error(err)
				return
			}
			if p.FormName() == "document" {
				var prefix [3]byte
				_, err := io.ReadFull(p, prefix[:])
				n, readErr := io.Copy(io.Discard, p)
				if err != nil || readErr != nil || string(prefix[:]) != "abc" || n != size-3 {
					t.Error(prefix, n, err, readErr)
				}
				fields["document"] = p.FileName()
			} else {
				b, err := io.ReadAll(p)
				if err != nil {
					t.Error(err)
				}
				fields[p.FormName()] = string(b)
			}
		}
		if fields["chat_id"] != "1234567890123" || fields["reply_parameters"] != `{"message_id":99}` ||
			fields["document"] != filepath.Base(path) {
			t.Error(fields)
		}
		fmt.Fprint(w, `{"message_id":101}`)
	}))
	defer s.Close()
	id, err := SendDocument(t.Context(), sendHTTP(s.URL), 1234567890123, 99, path)
	if err != nil || id != 101 {
		t.Fatal(id, err)
	}
}

func TestOversizeFileDoesNotSendOrBlockText(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var params map[string]any
		if r.URL.Path != "/sendMessage" || json.NewDecoder(r.Body).Decode(&params) != nil ||
			params["text"] != "OK" || len(params) != 3 {
			t.Error(r.URL, params)
		}
		fmt.Fprint(w, `{"message_id":45}`)
	}))
	defer s.Close()
	path := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, (50<<20)+1); err != nil {
		t.Fatal(err)
	}
	client := sendHTTP(s.URL)
	id, err := SendDocument(t.Context(), client, 42, 0, path)
	var failure *SendError
	if id != 0 || !errors.As(err, &failure) || !failure.Permanent || !strings.Contains(err.Error(), "50 MB") || calls.Load() != 0 {
		t.Fatal(id, err, calls.Load())
	}
	if id, err := SendMessage(t.Context(), client, 42, 0, "OK", nil); err != nil || id != 45 || calls.Load() != 1 {
		t.Fatal(id, err, calls.Load())
	}
}

type sendRejection struct {
	code int
	wait time.Duration
}

func (e sendRejection) Error() string                       { return http.StatusText(e.code) }
func (e sendRejection) TelegramError() (int, time.Duration) { return e.code, e.wait }

type failedCall struct{ err error }

func (c failedCall) Call(context.Context, string, string, io.Reader, any) error { return c.err }

func TestSendErrors(t *testing.T) {
	for _, tc := range []struct {
		err       error
		permanent bool
		wait      time.Duration
	}{
		{errors.New("network"), false, 0},
		{sendRejection{503, 0}, false, 0},
		{sendRejection{408, 0}, false, 0},
		{sendRejection{429, 0}, false, 0},
		{sendRejection{429, 7200 * time.Second}, false, 2 * time.Hour},
		{sendRejection{403, 0}, true, 0},
		{sendRejection{400, 0}, true, 0},
		{nil, false, 0}, // Missing message_id.
	} {
		id, err := SendMessage(t.Context(), failedCall{tc.err}, 42, 0, "Hi", nil)
		var failure *SendError
		if id != 0 || !errors.As(err, &failure) || failure.Permanent != tc.permanent || failure.RetryAfter != tc.wait ||
			tc.err != nil && !errors.Is(err, tc.err) {
			t.Errorf("%v: id %d, error %#v", tc.err, id, err)
		}
	}
}
