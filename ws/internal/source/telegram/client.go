// Package telegram talks to the Telegram Bot API.
package telegram

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

var api = "https://api.telegram.org"

type Client struct{ url string }

func New(token string) Client { return Client{api + "/bot" + token + "/"} }

type APIError struct {
	Code       int
	RetryAfter time.Duration
}

func (e *APIError) Error() string { return fmt.Sprintf("Telegram API error %d", e.Code) }

func (e *APIError) TelegramError() (int, time.Duration) { return e.Code, e.RetryAfter }

// Neither the request URL nor a server-provided description is safe to print.
func (c Client) Call(ctx context.Context, method, contentType string, body io.Reader, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+method, body)
	if err != nil {
		return errors.New("invalid Telegram request")
	}
	req.Header.Set("Content-Type", contentType)
	client := http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return cmp.Or(ctx.Err(), errors.New("cannot reach Telegram"))
	}
	defer resp.Body.Close()
	var reply struct {
		OK         bool
		Result     json.RawMessage
		Code       int `json:"error_code"`
		Parameters struct {
			RetryAfter int `json:"retry_after"`
		}
	}
	err = json.NewDecoder(resp.Body).Decode(&reply)
	if resp.StatusCode != http.StatusOK || reply.Code != 0 {
		return &APIError{cmp.Or(reply.Code, resp.StatusCode), time.Duration(reply.Parameters.RetryAfter) * time.Second}
	}
	if err != nil || !reply.OK || json.Unmarshal(reply.Result, result) != nil {
		return cmp.Or(ctx.Err(), errors.New("invalid Telegram response"))
	}
	return nil
}

type User struct {
	ID        int64
	Username  string
	FirstName string `json:"first_name"`
}

func (c Client) GetMe(ctx context.Context) (me User, err error) {
	err = c.Call(ctx, "getMe", "application/json", nil, &me)
	if err == nil && (me.ID == 0 || me.Username == "") {
		err = errors.New("missing Telegram bot identity")
	}
	return me, err
}
