package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"strconv"
	"time"
)

type Caller interface {
	Call(ctx context.Context, method, contentType string, body io.Reader, result any) error
}

func (c Client) signal(ctx context.Context, method string, params map[string]any) error {
	body, _ := json.Marshal(params)
	return c.Call(ctx, method, "application/json", bytes.NewReader(body), new(bool))
}

func (c Client) React(ctx context.Context, chat, message int64, emoji string) {
	c.signal(ctx, "setMessageReaction", map[string]any{"chat_id": chat, "message_id": message,
		"reaction": []map[string]string{{"type": "emoji", "emoji": emoji}}})
}

func (c Client) Typing(ctx context.Context, chat int64) error {
	return c.signal(ctx, "sendChatAction", map[string]any{"chat_id": chat, "action": "typing"})
}

func (c Client) AnswerCallback(ctx context.Context, id, text string) {
	c.signal(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": id, "text": text})
}

// SendError allows a retry on the normal schedule unless Permanent is set.
// RetryAfter is the minimum delay requested by Telegram.
type SendError struct {
	Err        error
	Permanent  bool
	RetryAfter time.Duration
}

func (e *SendError) Error() string { return e.Err.Error() }
func (e *SendError) Unwrap() error { return e.Err }

func send(ctx context.Context, client Caller, method, contentType string, body io.Reader) (int64, error) {
	var result struct {
		ID int64 `json:"message_id"`
	}
	err := client.Call(ctx, method, contentType, body, &result)
	if err == nil {
		if result.ID != 0 {
			return result.ID, nil
		}
		err = errors.New("missing Telegram message ID")
	}
	failure := &SendError{Err: err}
	var api interface{ TelegramError() (int, time.Duration) }
	if errors.As(err, &api) {
		code, delay := api.TelegramError()
		failure.RetryAfter = delay
		failure.Permanent = code >= 400 && code < 500 && code != 408 && code != 429
	}
	return 0, failure
}

// SendMessage sends one part from Format. A zero replyTo starts a new message.
func SendMessage(ctx context.Context, client Caller, chat, replyTo int64, text string, options []string) (int64, error) {
	params := map[string]any{"chat_id": chat, "text": text, "parse_mode": "HTML"}
	if replyTo != 0 {
		params["reply_parameters"] = map[string]int64{"message_id": replyTo}
	}
	if len(options) != 0 {
		var rows [][]map[string]string
		for i, option := range options {
			rows = append(rows, []map[string]string{{"text": option, "callback_data": strconv.Itoa(i)}})
		}
		params["reply_markup"] = map[string]any{"inline_keyboard": rows}
	}
	body, _ := json.Marshal(params)
	return send(ctx, client, "sendMessage", "application/json", bytes.NewReader(body))
}

func CheckDocument(info os.FileInfo) error {
	if info.Size() > 50<<20 {
		return &SendError{Err: fmt.Errorf("%s exceeds Telegram's 50 MB limit", info.Name()), Permanent: true}
	}
	return nil
}

// SendDocument uploads one attachment without buffering its contents.
func SendDocument(ctx context.Context, client Caller, chat, replyTo int64, path string) (int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, &SendError{Err: err, Permanent: true}
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return 0, &SendError{Err: err, Permanent: true}
	}
	if err := CheckDocument(info); err != nil {
		return 0, err
	}

	// Insert the file between the form headers and the closing boundary.
	var form bytes.Buffer
	w := multipart.NewWriter(&form)
	w.WriteField("chat_id", strconv.FormatInt(chat, 10))
	if replyTo != 0 {
		w.WriteField("reply_parameters", fmt.Sprintf(`{"message_id":%d}`, replyTo))
	}
	w.CreateFormFile("document", info.Name())
	split := form.Len()
	w.Close()
	body := io.MultiReader(bytes.NewReader(form.Bytes()[:split]), file, bytes.NewReader(form.Bytes()[split:]))
	return send(ctx, client, "sendDocument", w.FormDataContentType(), body)
}
