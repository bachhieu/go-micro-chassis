package firebase

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"firebase.google.com/go/v4/messaging"
	"google.golang.org/api/option"

	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/noti"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

// privateKey is slow to make: the tests share it.
var privateKey = sync.OnceValue(func() string {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		panic(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
})

// credentials returns a service account key whose tokens come from tokenURL.
func credentials(t *testing.T, tokenURL string) config.Secret {
	t.Helper()
	b, err := json.Marshal(map[string]string{
		"type": "service_account", "project_id": "shop", "private_key_id": "1", "private_key": privateKey(),
		"client_email": "push@shop.iam.gserviceaccount.com", "client_id": "1", "token_uri": tokenURL,
	})
	if err != nil {
		t.Fatal(err)
	}
	return config.Secret(b)
}

// newClient returns a client of a server that answers for each device.
func newClient(t *testing.T, timeout time.Duration) *Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"access","token_type":"Bearer","expires_in":3600}`)
	})
	mux.HandleFunc("POST /v1/projects/shop/messages:send", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Message struct {
				Fid          string
				Notification struct{ Title string }
			}
		}
		err := json.NewDecoder(r.Body).Decode(&body)
		if err != nil || r.Header.Get("Authorization") != "Bearer access" || body.Message.Notification.Title != "Hi" {
			t.Errorf("request = %+v, %v, Authorization %q", body, err, r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		fail := func(status int, code string) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":{"status":"X","message":"`+code+`","details":[{
				"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"`+code+`"}]}}`)
		}
		switch body.Message.Fid {
		case "gone":
			fail(http.StatusNotFound, "UNREGISTERED")
		case "busy":
			fail(http.StatusTooManyRequests, "QUOTA_EXCEEDED")
		case "broken":
			fail(http.StatusInternalServerError, "INTERNAL")
		case "slow":
			<-r.Context().Done()
		default:
			_, _ = io.WriteString(w, `{"name":"projects/shop/messages/1"}`)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	// The context of the caller ends before the first message.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg := ClientConfig{Credentials: credentials(t, srv.URL+"/token"), Timeout: timeout}
	c, err := New(ctx, "test", cfg, option.WithEndpoint(srv.URL+"/v1"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var hi = &messaging.Notification{Title: "Hi"}

func TestSendReportsWhatARetryCanFix(t *testing.T) {
	t.Parallel()
	c := newClient(t, 10*time.Second)
	tests := []struct {
		name         string
		message      *messaging.Message
		sent         bool
		rejected     bool
		unregistered bool
	}{
		{name: "device", message: &messaging.Message{Fid: "ok", Notification: hi}, sent: true},
		{name: "topic", message: &messaging.Message{Topic: "news", Notification: hi}, sent: true},
		{name: "app removed", message: &messaging.Message{Fid: "gone", Notification: hi}, rejected: true, unregistered: true},
		{name: "quota", message: &messaging.Message{Fid: "busy", Notification: hi}},
		{name: "server error", message: &messaging.Message{Fid: "broken", Notification: hi}},
		{name: "no target", message: &messaging.Message{Notification: hi}, rejected: true},
		{name: "nil", rejected: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := c.Send(t.Context(), tt.message)
			if (err == nil) != tt.sent || errors.Is(err, noti.ErrRejected) != tt.rejected ||
				errors.Is(err, ErrUnregistered) != tt.unregistered {
				t.Errorf("Send = %v; want %+v", err, tt)
			}
		})
	}
}

func TestSendMulticastReportsEachDevice(t *testing.T) {
	t.Parallel()
	c := newClient(t, 10*time.Second)
	resp, err := c.SendMulticast(t.Context(), &messaging.MulticastMessage{Fids: []string{"ok", "gone", "broken"}, Notification: hi})
	if err != nil {
		t.Fatalf("one device took it: %v", err)
	}
	if resp.SuccessCount != 1 || !messaging.IsUnregistered(resp.Responses[1].Error) || messaging.IsUnregistered(resp.Responses[2].Error) {
		t.Errorf("response = %+v", resp)
	}

	for _, tt := range []struct {
		devices  []string
		rejected bool
	}{
		{[]string{"gone", "gone"}, true},
		{[]string{"gone", "broken"}, false},
		{nil, true},
		{make([]string, MaxTargets+1), true},
	} {
		_, err := c.SendMulticast(t.Context(), &messaging.MulticastMessage{Fids: tt.devices, Notification: hi})
		if err == nil || errors.Is(err, noti.ErrRejected) != tt.rejected {
			t.Errorf("%d devices: %v, want rejected = %v", len(tt.devices), err, tt.rejected)
		}
	}
	if _, err := c.SendMulticast(t.Context(), nil); !errors.Is(err, noti.ErrRejected) {
		t.Errorf("nil: %v, want ErrRejected", err)
	}
}

func TestSendStopsAtTheTimeout(t *testing.T) {
	t.Parallel()
	c := newClient(t, 300*time.Millisecond)
	err := c.Send(t.Context(), &messaging.Message{Fid: "slow", Notification: hi})
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, noti.ErrRejected) {
		t.Errorf("Send = %v, want DeadlineExceeded", err)
	}
}

func TestRefusedKeyIsRejected(t *testing.T) {
	t.Parallel()
	err := classify(errors.New(`auth: cannot fetch token: 400 {"error":"invalid_grant"}`))
	if !errors.Is(err, noti.ErrRejected) {
		t.Errorf("classify = %v, want ErrRejected", err)
	}
}

// TestModule replaces the process config: not parallel.
func TestModule(t *testing.T) {
	use := func(client map[string]any) {
		c, err := config.New(config.WithOverrides(map[string]any{
			"noti": map[string]any{"firebase": map[string]any{"app": client}},
		}))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(config.ReplaceCfg(c))
	}
	for name, client := range map[string]map[string]any{
		"none":         {"timeout": "5s"},
		"a path":       {"credentials": "/run/s3cret.json"},
		"other type":   {"credentials": `{"type":"authorized_user","client_secret":"s3cret"}`},
		"no timeout":   {"credentials": string(credentials(t, "http://127.0.0.1")), "timeout": "0s"},
		"a broken key": {"credentials": `{"type":"service_account","project_id":"p","client_email":"a@b","private_key":"s3cret"}`},
		"a wrong key":  {"credentials": `{"type":"service_account","project_id":"p","private_key":"s3cret"}`},
	} {
		use(client)
		if err := Module().Init(t.Context()); err == nil || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: Init = %v, want an error without the credentials", name, err)
		}
	}

	use(map[string]any{"credentials": string(credentials(t, "http://127.0.0.1"))})
	if err := Module().Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	if c, err := GetClient("app"); err != nil || c.cfg.Timeout != 30*time.Second {
		t.Errorf("GetClient = %v; want a client with the defaults", err)
	}
	if err := Module().Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := GetClient("app"); !errors.Is(err, noti.ErrClientNotReady) {
		t.Errorf("after Stop: %v, want ErrClientNotReady", err)
	}
}
