package discord

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/noti"
)

const token = "test-token"

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

func newClient(t *testing.T, apiURL string, change func(*ClientConfig)) *Client {
	t.Helper()
	cfg := DefaultClientConfig()
	cfg.Token, cfg.ChannelID, cfg.APIURL = token, "100", apiURL
	if change != nil {
		change(&cfg)
	}
	c, err := New("ops", cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

func assertNoToken(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("error = nil")
	}
	if strings.Contains(err.Error(), "test-token") {
		t.Errorf("error holds the token: %v", err)
	}
}

func TestSendPostsMessage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		msg  Message
		path string
		want string
	}{
		{
			"default channel", Message{Content: "hi @everyone"}, "/channels/100/messages",
			`{"content":"hi @everyone","allowed_mentions":{"parse":[]}}`,
		},
		{"mentions", Message{Content: "hi @everyone", AllowMentions: true}, "/channels/100/messages", `{"content":"hi @everyone"}`},
		{"escaped channel", Message{ChannelID: "../7", Content: "hi", AllowMentions: true}, "/channels/..%2F7/messages", `{"content":"hi"}`},
		{
			"embeds only",
			Message{ChannelID: "7", Embeds: []Embed{{
				Title: "t", Description: "d", URL: "https://example.com", Color: 255,
				Fields: []EmbedField{{Name: "n", Value: "v", Inline: true}, {Name: "m", Value: "w"}},
			}}},
			"/channels/7/messages",
			`{"embeds":[{"title":"t","description":"d","url":"https://example.com","color":255,` +
				`"fields":[{"name":"n","value":"v","inline":true},{"name":"m","value":"w"}]}],"allowed_mentions":{"parse":[]}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			apiURL := serve(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.EscapedPath() != tt.path ||
					r.Header.Get("Content-Type") != "application/json" ||
					r.Header.Get("Authorization") != "Bot "+token ||
					r.Header.Get("User-Agent") != "DiscordBot (https://github.com/bachhieu/go-micro-chassis, 1.0)" {
					t.Errorf("request = %s %s %v", r.Method, r.URL, r.Header)
				}
				if body, err := io.ReadAll(r.Body); err != nil || string(body) != tt.want {
					t.Errorf("body = %s, %v, want %s", body, err, tt.want)
				}
				_, _ = io.WriteString(w, `{"id":"1"}`)
			})
			if err := newClient(t, apiURL+"/", nil).Send(context.Background(), tt.msg); err != nil {
				t.Errorf("Send: %v", err)
			}
		})
	}
}

func TestSendRejectsIncompleteMessage(t *testing.T) {
	t.Parallel()
	apiURL := serve(t, func(http.ResponseWriter, *http.Request) { t.Error("the API was called") })
	c := newClient(t, apiURL, func(cfg *ClientConfig) { cfg.ChannelID = "" })
	for _, m := range []Message{{Content: "hi"}, {ChannelID: "1"}, {ChannelID: "1", Content: " \n"}} {
		if err := c.Send(context.Background(), m); !errors.Is(err, noti.ErrRejected) {
			t.Errorf("Send(%+v) = %v, want ErrRejected", m, err)
		}
	}
}

func TestSendReportsFailure(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		status   int
		body     string
		rejected bool
		want     string
	}{
		{"bad request", 400, `{"code":50035,"message":"Invalid Form Body"}`, true, "400 Invalid Form Body (code 50035)"},
		{"bad token", 401, `{"code":0,"message":"401: Unauthorized"}`, true, "401 401: Unauthorized (code 0)"},
		{
			"too many requests", 429, `{"message":"You are being rate limited.","retry_after":1.5,"global":false}`,
			false, "429 Too Many Requests, retry after 1.5s",
		},
		{"server error", 500, `{"code":0,"message":"oops"}`, false, "500 oops (code 0)"},
		{"error page", 502, "<html>proxy page</html>", false, "502 unexpected response"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			apiURL := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			})
			err := newClient(t, apiURL, nil).Send(context.Background(), Message{Content: "hi"})
			assertNoToken(t, err)
			if errors.Is(err, noti.ErrRejected) != tt.rejected || !strings.HasSuffix(err.Error(), ": "+tt.want) {
				t.Errorf("Send = %v, want rejected %v and %q", err, tt.rejected, tt.want)
			}
		})
	}
}

func TestSendDoesNotFollowRedirect(t *testing.T) {
	t.Parallel()
	apiURL := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/channels/") {
			t.Errorf("followed the redirect to %s", r.URL.Path)
		}
		http.Redirect(w, r, "/elsewhere"+r.URL.Path, http.StatusTemporaryRedirect)
	})
	err := newClient(t, apiURL, nil).Send(context.Background(), Message{Content: "hi"})
	assertNoToken(t, err)
	if !errors.Is(err, noti.ErrRejected) {
		t.Errorf("Send = %v, want ErrRejected", err)
	}
}

func TestSendHidesTokenWhenNetworkFails(t *testing.T) {
	t.Parallel()
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	release := make(chan struct{})
	slow := serve(t, func(http.ResponseWriter, *http.Request) { <-release })
	t.Cleanup(func() { close(release) }) // before the server closes: it waits for the handler
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name   string
		ctx    context.Context
		apiURL string
		change func(*ClientConfig)
		want   error // nil: any
	}{
		{"connection refused", context.Background(), down.URL, nil, nil},
		{"canceled", canceled, slow, nil, context.Canceled},
		{"timeout", context.Background(), slow, func(cfg *ClientConfig) { cfg.Timeout = 20 * time.Millisecond }, context.DeadlineExceeded},
		{"token that breaks the header", context.Background(), down.URL, func(cfg *ClientConfig) { cfg.Token = "%zz\ntest-token" }, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := newClient(t, tt.apiURL, tt.change).Send(tt.ctx, Message{Content: "hi"})
			assertNoToken(t, err)
			if errors.Is(err, noti.ErrRejected) || (tt.want != nil && !errors.Is(err, tt.want)) {
				t.Errorf("Send = %v, want %v and not ErrRejected", err, tt.want)
			}
		})
	}
}

func TestValidateReportsBadConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		change func(*ClientConfig)
		want   string // empty: valid
	}{
		{"defaults and token", func(*ClientConfig) {}, ""},
		{"no token", func(c *ClientConfig) { c.Token = "" }, "token"},
		{"no timeout", func(c *ClientConfig) { c.Timeout = 0 }, "timeout"},
		{"no api url", func(c *ClientConfig) { c.APIURL = "" }, "api_url"},
		{"other scheme", func(c *ClientConfig) { c.APIURL = "ftp://example.com" }, "api_url"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := DefaultClientConfig()
			cfg.Token = token
			tt.change(&cfg)
			_, err := New("ops", cfg)
			if tt.want == "" {
				if err != nil {
					t.Errorf("New: %v", err)
				}
				return
			}
			assertNoToken(t, err)
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("New = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestModuleServesClientsOfConfig(t *testing.T) {
	called := false
	apiURL := serve(t, func(w http.ResponseWriter, r *http.Request) {
		called = true
		if want := "/channels/1234567890123456789/messages"; r.URL.Path != want {
			t.Errorf("path = %s, want %s", r.URL.Path, want)
		}
		body, _ := io.ReadAll(r.Body)
		if want := `{"content":"hi","allowed_mentions":{"parse":[]}}`; string(body) != want {
			t.Errorf("body = %s, want %s", body, want)
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	cfg, err := config.New(config.WithOverrides(map[string]any{
		"noti.discord.ops.token":      token,
		"noti.discord.ops.channel_id": int64(1234567890123456789), // as YAML reads it without quotes
		"noti.discord.ops.api_url":    apiURL,
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(cfg))

	ctx := context.Background()
	if _, err := GetClient("ops"); !errors.Is(err, noti.ErrClientNotReady) {
		t.Errorf("GetClient before Init = %v, want ErrClientNotReady", err)
	}
	if err := Module().Init(ctx); err != nil {
		t.Fatal(err)
	}
	c, err := GetClient("ops")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Send(ctx, Message{Content: "hi"}); err != nil || !called {
		t.Errorf("Send = %v, called %v", err, called)
	}
	if _, err := GetClient("other"); !errors.Is(err, noti.ErrClientNotFound) {
		t.Errorf("GetClient(other) = %v, want ErrClientNotFound", err)
	}
	if err := Module().Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := GetClient("ops"); !errors.Is(err, noti.ErrClientNotReady) {
		t.Errorf("GetClient after Stop = %v, want ErrClientNotReady", err)
	}
}
