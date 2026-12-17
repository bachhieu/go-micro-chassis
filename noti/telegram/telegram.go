// Package telegram sends messages as a Telegram bot. It only sends: it does not
// read messages or answer commands. See package noti for how to register it:
//
//	noti:
//	  telegram:
//	    ops:
//	      token: ${env:TELEGRAM_TOKEN}
//	      chat_id: "-1001234567890"
//
//	bot, err := telegram.GetClient("ops")
//	...
//	err = bot.Send(ctx, telegram.Message{Text: "deploy finished"})
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/noti"
	"github.com/bachhieu/go-micro-chassis/noti/internal/httpapi"
)

// Values of Message.ParseMode. Escape the text that comes from users, such as
// with html.EscapeString for ParseModeHTML: Telegram rejects a message whose
// markup is broken.
const (
	ParseModeHTML       = "HTML"
	ParseModeMarkdownV2 = "MarkdownV2"
)

// Message is a text message.
type Message struct {
	// ChatID is where to send: an ID, or @name for a public channel. Empty
	// means the chat of the config.
	ChatID string
	// Text is required. Telegram rejects more than 4096 characters.
	Text string
	// ParseMode is ParseModeHTML, ParseModeMarkdownV2 or empty for plain text.
	ParseMode string
	// ThreadID is the topic of a forum group; 0 means none.
	ThreadID int
	// Silent delivers without a sound.
	Silent bool
}

// clients are the clients of the process.
var clients = noti.NewManager("telegram", open)

// Module returns the module to register in the app. It reads the section
// noti.telegram.
func Module() *noti.Manager[*Client] { return clients }

// GetClient returns the client of that name, noti.ErrClientNotReady or
// noti.ErrClientNotFound.
func GetClient(name string) (*Client, error) { return clients.Client(name) }

func open(_ context.Context, name, section string) (*Client, error) {
	cfg := DefaultClientConfig()
	if err := config.UnmarshalKey(section, &cfg); err != nil {
		return nil, err
	}
	return New(name, cfg)
}

// Client sends messages as one bot. It is safe for concurrent use.
type Client struct {
	endpoint string // holds the token: never log it or put it in an error
	chatID   string
	http     *http.Client
	observer *noti.Observer
}

// New returns a client. name labels its spans and metrics.
func New(name string, cfg ClientConfig) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	observer, err := noti.NewObserver("telegram", name)
	if err != nil {
		return nil, err
	}
	return &Client{
		endpoint: strings.TrimRight(cfg.APIURL, "/") + "/bot" + url.PathEscape(cfg.Token.Reveal()) + "/sendMessage",
		chatID:   cfg.ChatID,
		http:     httpapi.NewClient(cfg.Timeout),
		observer: observer,
	}, nil
}

type request struct {
	ChatID    string `json:"chat_id"`
	Text      string `json:"text"`
	ParseMode string `json:"parse_mode,omitempty"`
	ThreadID  int    `json:"message_thread_id,omitempty"`
	Silent    bool   `json:"disable_notification,omitempty"`
}

type response struct {
	OK          bool   `json:"ok"`
	ErrorCode   int    `json:"error_code"`
	Description string `json:"description"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"` // seconds
	} `json:"parameters"`
}

// Send sends m. A nil error means that Telegram posted it in the chat.
func (c *Client) Send(ctx context.Context, m Message) error {
	return c.observer.Send(ctx, func(ctx context.Context) error { return c.send(ctx, m) })
}

func (c *Client) send(ctx context.Context, m Message) error {
	if m.ChatID == "" {
		m.ChatID = c.chatID
	}
	if m.ChatID == "" {
		return fmt.Errorf("%w: no chat ID", noti.ErrRejected)
	}
	if strings.TrimSpace(m.Text) == "" {
		return fmt.Errorf("%w: empty message", noti.ErrRejected)
	}
	status, body, err := httpapi.Post(ctx, c.http, c.endpoint, nil, request(m))
	if err != nil {
		return err
	}
	return check(status, body)
}

func check(status int, body []byte) error {
	var r response
	_ = json.Unmarshal(body, &r) // a proxy may answer with a page: r stays empty
	if httpapi.Success(status) {
		if r.OK || bytes.HasPrefix(body, []byte(`{"ok":true`)) { // the rest may be cut
			return nil
		}
		if r.ErrorCode != 0 {
			status = r.ErrorCode
		}
	}
	reason := r.Description
	switch {
	case r.Parameters.RetryAfter > 0:
		reason = fmt.Sprintf("%s, retry after %ds", http.StatusText(http.StatusTooManyRequests), r.Parameters.RetryAfter)
	case reason == "":
		reason = "unexpected response"
	}
	return httpapi.StatusError(status, reason)
}
