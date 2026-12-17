// Package firebase sends push notifications to mobile and web apps through
// Firebase Cloud Messaging. See package noti for how to register it:
//
//	noti:
//	  firebase:
//	    app:
//	      credentials: ${file:/run/secrets/firebase.json}
//
//	push, err := firebase.GetClient("app")
//	...
//	err = push.Send(ctx, &messaging.Message{
//		Fid: device, Notification: &messaging.Notification{Title: "Order shipped"},
//	})
//
// The messages are those of the Firebase SDK, package
// firebase.google.com/go/v4/messaging. The SDK retries a network error and a
// 503 response within the timeout, so a device may get a message twice.
package firebase

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	fb "firebase.google.com/go/v4"
	"firebase.google.com/go/v4/errorutils"
	"firebase.google.com/go/v4/messaging"
	"google.golang.org/api/option"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/noti"
)

// MaxTargets is how many devices one SendMulticast can reach.
const MaxTargets = 500

// ErrUnregistered means that the app is no longer on the device: delete its
// ID. Such an error is noti.ErrRejected too.
var ErrUnregistered = errors.New("device not registered")

// clients are the clients of the process.
var clients = noti.NewManager("firebase", open)

// Module returns the module to register in the app. It reads the section
// noti.firebase.
func Module() *noti.Manager[*Client] { return clients }

// GetClient returns the client of that name, noti.ErrClientNotReady or
// noti.ErrClientNotFound.
func GetClient(name string) (*Client, error) {
	return clients.Client(name) //nolint:wrapcheck // names the section and the client
}

func open(ctx context.Context, name, section string) (*Client, error) {
	cfg := DefaultClientConfig()
	if err := config.UnmarshalKey(section, &cfg); err != nil {
		return nil, err //nolint:wrapcheck // wrapped by the manager
	}
	return New(ctx, name, cfg)
}

// Client sends messages to the devices of one Firebase project. It is safe for
// concurrent use.
type Client struct {
	cfg      ClientConfig
	observer *noti.Observer
	fcm      *messaging.Client
}

// New returns a client. name labels its spans and metrics. opts are added to
// the options of the SDK, such as an endpoint.
func New(ctx context.Context, name string, cfg ClientConfig, opts ...option.ClientOption) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	// The SDK keeps ctx to fetch tokens: it must outlive the caller's.
	ctx = context.WithoutCancel(ctx)
	opts = append([]option.ClientOption{
		option.WithAuthCredentialsJSON(option.ServiceAccount, []byte(cfg.Credentials.Reveal())),
	}, opts...)
	app, err := fb.NewApp(ctx, &fb.Config{}, opts...)
	if err != nil {
		return nil, fmt.Errorf("create app: %w", err)
	}
	fcm, err := app.Messaging(ctx)
	if err != nil {
		return nil, fmt.Errorf("create messaging client: %w", err)
	}
	observer, err := noti.NewObserver("firebase", name)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the package
	}
	return &Client{cfg: cfg, observer: observer, fcm: fcm}, nil
}

// Send sends m to one target: a device (Fid, or the deprecated Token), a topic or a condition.
// The error is ErrUnregistered when the app is no longer on the device.
func (c *Client) Send(ctx context.Context, m *messaging.Message) error {
	return c.send(ctx, func(ctx context.Context) error {
		// SendEach, and not Send, tells a message that is not valid from a
		// failed request.
		resp, err := c.fcm.SendEach(ctx, []*messaging.Message{m})
		if err != nil {
			return fmt.Errorf("%w: %w", noti.ErrRejected, err)
		}
		return classify(resp.Responses[0].Error)
	})
}

// SendMulticast sends m to up to MaxTargets devices. The error is nil once one
// of them took the message. The response has the result of each, the tokens in
// order and then the Fids: delete those for which messaging.IsUnregistered of
// the Error is true, and retry the other failures alone. The response is nil
// when m is not valid.
func (c *Client) SendMulticast(ctx context.Context, m *messaging.MulticastMessage) (*messaging.BatchResponse, error) {
	var resp *messaging.BatchResponse
	err := c.send(ctx, func(ctx context.Context) error {
		if m == nil {
			return fmt.Errorf("%w: no message", noti.ErrRejected)
		}
		var err error
		if resp, err = c.fcm.SendEachForMulticast(ctx, m); err != nil {
			return fmt.Errorf("%w: %w", noti.ErrRejected, err) // only its checks of m fail
		}
		if resp.SuccessCount > 0 {
			return nil
		}
		// A retry helps as soon as it can help one device.
		for _, r := range resp.Responses {
			if err = classify(r.Error); !errors.Is(err, noti.ErrRejected) {
				break
			}
		}
		return fmt.Errorf("all %d devices failed, such as: %w", resp.FailureCount, err)
	})
	return resp, err
}

func (c *Client) send(ctx context.Context, call func(context.Context) error) error {
	return c.observer.Send(ctx, func(ctx context.Context) error { //nolint:wrapcheck // names the client
		ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
		defer cancel()
		err := call(ctx)
		if err != nil && ctx.Err() != nil && !errors.Is(err, noti.ErrRejected) { // the SDK hides it
			return fmt.Errorf("%w: %w", context.Cause(ctx), err)
		}
		return err
	})
}

// classify marks the errors that a retry cannot fix: 4xx responses, except
// those that ask to wait, and a service account key that Google refuses.
func classify(err error) error {
	if err == nil {
		return nil
	}
	resp := errorutils.HTTPResponse(err) //nolint:bodyclose // the SDK has closed it
	if resp != nil && resp.StatusCode >= 400 && resp.StatusCode < 500 &&
		resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusRequestTimeout {
		if messaging.IsUnregistered(err) { // it does not look into wrapped errors
			err = fmt.Errorf("%w: %w", ErrUnregistered, err)
		}
		return fmt.Errorf("%w: %w", noti.ErrRejected, err)
	}
	// The SDK keeps only the text of a failed login, with the code of OAuth 2.
	if resp == nil && strings.Contains(err.Error(), "invalid_grant") {
		return fmt.Errorf("%w: service account key refused: %w", noti.ErrRejected, err)
	}
	return err
}
