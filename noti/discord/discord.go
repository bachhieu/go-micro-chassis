// Package discord sends messages as a Discord bot. It only sends: it does not
// read messages or answer commands. See package noti for how to register it:
//
//	noti:
//	  discord:
//	    ops:
//	      token: ${env:DISCORD_TOKEN}
//	      channel_id: "1234567890123456789"
//
//	bot, err := discord.GetClient("ops")
//	...
//	err = bot.Send(ctx, discord.Message{Content: "deploy finished"})
package discord

import (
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

// userAgent has the form that Discord requires: it may block others.
const userAgent = "DiscordBot (https://github.com/bachhieu/go-micro-chassis, 1.0)"

// Message is a message with a text, embeds or both.
type Message struct {
	// ChannelID is where to send. Empty means the channel of the config.
	ChannelID string
	// Content is the text, in Discord Markdown. Discord rejects more than 2000
	// characters.
	Content string
	Embeds  []Embed
	// AllowMentions lets the mentions in Content, such as @everyone, notify
	// people. Leave it false when the text comes from users.
	AllowMentions bool
}

// Embed is a card shown under the text.
type Embed struct {
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	// URL is the link of the title.
	URL string `json:"url,omitempty"`
	// Color is 0xRRGGBB; 0 means the default one.
	Color  int          `json:"color,omitempty"`
	Fields []EmbedField `json:"fields,omitempty"`
}

// EmbedField is a name and a value in an Embed. Discord requires both.
type EmbedField struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	// Inline puts the field on the same line as its inline neighbors.
	Inline bool `json:"inline,omitempty"`
}

// clients are the clients of the process.
var clients = noti.NewManager("discord", open)

// Module returns the module to register in the app. It reads the section
// noti.discord.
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
	apiURL    string
	channelID string
	header    http.Header // holds the token; read only
	http      *http.Client
	observer  *noti.Observer
}

// New returns a client. name labels its spans and metrics.
func New(name string, cfg ClientConfig) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	observer, err := noti.NewObserver("discord", name)
	if err != nil {
		return nil, err
	}
	return &Client{
		apiURL:    strings.TrimRight(cfg.APIURL, "/"),
		channelID: cfg.ChannelID,
		header: http.Header{
			"Authorization": {"Bot " + cfg.Token.Reveal()},
			"User-Agent":    {userAgent},
		},
		http:     httpapi.NewClient(cfg.Timeout),
		observer: observer,
	}, nil
}

type request struct {
	Content         string           `json:"content,omitempty"`
	Embeds          []Embed          `json:"embeds,omitempty"`
	AllowedMentions *allowedMentions `json:"allowed_mentions,omitempty"`
}

type allowedMentions struct {
	Parse []string `json:"parse"`
}

type response struct {
	Code       int     `json:"code"`
	Message    string  `json:"message"`
	RetryAfter float64 `json:"retry_after"` // seconds
}

// Send sends m. A nil error means that Discord posted it in the channel.
func (c *Client) Send(ctx context.Context, m Message) error {
	return c.observer.Send(ctx, func(ctx context.Context) error { return c.send(ctx, m) })
}

func (c *Client) send(ctx context.Context, m Message) error {
	channelID := m.ChannelID
	if channelID == "" {
		channelID = c.channelID
	}
	if channelID == "" {
		return fmt.Errorf("%w: no channel ID", noti.ErrRejected)
	}
	if strings.TrimSpace(m.Content) == "" && len(m.Embeds) == 0 {
		return fmt.Errorf("%w: empty message", noti.ErrRejected)
	}
	req := request{Content: m.Content, Embeds: m.Embeds}
	if !m.AllowMentions {
		req.AllowedMentions = &allowedMentions{Parse: []string{}} // null would not turn mentions off
	}
	target := c.apiURL + "/channels/" + url.PathEscape(channelID) + "/messages"
	status, body, err := httpapi.Post(ctx, c.http, target, c.header, req)
	if err != nil {
		return err
	}
	return check(status, body)
}

func check(status int, body []byte) error {
	if httpapi.Success(status) {
		return nil
	}
	var r response
	_ = json.Unmarshal(body, &r) // a proxy may answer with a page: r stays empty
	reason := "unexpected response"
	switch {
	case r.RetryAfter > 0:
		reason = fmt.Sprintf("%s, retry after %gs", http.StatusText(http.StatusTooManyRequests), r.RetryAfter)
	case r.Message != "":
		reason = fmt.Sprintf("%s (code %d)", r.Message, r.Code)
	}
	return httpapi.StatusError(status, reason)
}
