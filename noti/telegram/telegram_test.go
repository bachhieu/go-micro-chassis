package telegram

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

const token = "123456:test-token"

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

func newClient(t *testing.T, apiURL string, change func(*ClientConfig)) *Client {
	t.Helper()
	cfg := DefaultClientConfig()
	cfg.Token, cfg.ChatID, cfg.APIURL = token, "-100", apiURL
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
		want string
	}{
		{"default chat", Message{Text: "hi"}, `{"chat_id":"-100","text":"hi"}`},
		{
			"every field",
			Message{ChatID: "@news", Text: "*hi*", ParseMode: ParseModeMarkdownV2, ThreadID: 7, Silent: true},
			`{"chat_id":"@news","text":"*hi*","parse_mode":"MarkdownV2","message_thread_id":7,"disable_notification":true}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			apiURL := serve(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/bot"+token+"/sendMessage" ||
					r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("request = %s %s %v", r.Method, r.URL, r.Header)
				}
				if body, err := io.ReadAll(r.Body); err != nil || string(body) != tt.want {
					t.Errorf("body = %s, %v, want %s", body, err, tt.want)
				}
				_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1}}`)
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
	c := newClient(t, apiURL, func(cfg *ClientConfig) { cfg.ChatID = "" })
	for _, m := range []Message{{Text: "hi"}, {ChatID: "1"}, {ChatID: "1", Text: " \n"}} {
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
		{"bad request", 400, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`, true, "400 Bad Request: chat not found"},
		{"bad token", 401, `{"ok":false,"error_code":401,"description":"Unauthorized"}`, true, "401 Unauthorized"},
		{
			"too many requests", 429,
			`{"ok":false,"error_code":429,"description":"Too Many Requests: retry after 5","parameters":{"retry_after":5}}`,
			false, "429 Too Many Requests, retry after 5s",
		},
		{"server error", 500, `{"ok":false,"error_code":500,"description":"Internal Server Error"}`, false, "500 Internal Server Error"},
		{"not ok with status 200", 200, `{"ok":false,"error_code":403,"description":"Forbidden"}`, true, "403 Forbidden"},
		{"ok with status 502", 502, `{"ok":true}`, false, "502 unexpected response"},
		{"error page", 502, "<html>proxy page</html>", false, "502 unexpected response"},
		{"page with status 200", 200, "<html>proxy page</html>", false, "200 unexpected response"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			apiURL := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			})
			err := newClient(t, apiURL, nil).Send(context.Background(), Message{Text: "hi"})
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
		if !strings.HasPrefix(r.URL.Path, "/bot") {
			t.Errorf("followed the redirect to %s", r.URL.Path)
		}
		http.Redirect(w, r, "/elsewhere"+r.URL.Path, http.StatusTemporaryRedirect)
	})
	err := newClient(t, apiURL, nil).Send(context.Background(), Message{Text: "hi"})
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
		{"token that breaks the URL", context.Background(), down.URL, func(cfg *ClientConfig) { cfg.Token = "%zz\ntest-token" }, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := newClient(t, tt.apiURL, tt.change).Send(tt.ctx, Message{Text: "hi"})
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
		body, _ := io.ReadAll(r.Body)
		if want := `{"chat_id":"-1001234567890","text":"hi"}`; string(body) != want {
			t.Errorf("body = %s, want %s", body, want)
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	cfg, err := config.New(config.WithOverrides(map[string]any{
		"noti.telegram.ops.token":   token,
		"noti.telegram.ops.chat_id": int64(-1001234567890), // as YAML reads it without quotes
		"noti.telegram.ops.api_url": apiURL,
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
	if err := c.Send(ctx, Message{Text: "hi"}); err != nil || !called {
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

func TestCheckAcceptsACutSuccess(t *testing.T) {
	t.Parallel()
	if err := check(http.StatusOK, []byte(`{"ok":true,"result":{"mess`)); err != nil {
		t.Errorf("check = %v, want nil: a retry would post it twice", err)
	}
	if err := check(http.StatusOK, []byte("<html>")); err == nil {
		t.Error("check of a page = nil, want an error")
	}
}
