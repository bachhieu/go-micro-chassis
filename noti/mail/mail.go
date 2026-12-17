// Package mail sends email through an SMTP server: AWS SES, SendGrid, Mailgun,
// a company server. See package noti for how to register it:
//
//	noti:
//	  mail:
//	    default:
//	      host: email-smtp.eu-west-1.amazonaws.com
//	      username: ${env:SMTP_USERNAME}
//	      password: ${env:SMTP_PASSWORD}
//	      from: "Orders <no-reply@example.com>"
//
//	mailer, err := mail.GetClient("default")
//	...
//	err = mailer.Send(ctx, mail.Message{
//		To: []string{"ann@example.com"}, Subject: "Your order", Template: orderMail, Data: order,
//	})
package mail

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"os"
	"strconv"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/noti"
)

// clients are the clients of the process.
var clients = noti.NewManager("mail", open)

// Module returns the module to register in the app. It reads the section
// noti.mail.
func Module() *noti.Manager[*Client] { return clients }

// GetClient returns the client of that name, noti.ErrClientNotReady or
// noti.ErrClientNotFound.
func GetClient(name string) (*Client, error) {
	return clients.Client(name)
}

func open(_ context.Context, name, section string) (*Client, error) {
	cfg := DefaultClientConfig()
	if err := config.UnmarshalKey(section, &cfg); err != nil {
		return nil, err
	}
	return New(name, cfg)
}

// Client sends messages through one SMTP server, with a connection for each. It
// is safe for concurrent use.
type Client struct {
	cfg      ClientConfig
	observer *noti.Observer
	roots    *x509.CertPool // nil: those of the system
}

// New returns a client. name labels its spans and metrics.
func New(name string, cfg ClientConfig) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	observer, err := noti.NewObserver("mail", name)
	if err != nil {
		return nil, err
	}
	return &Client{cfg: cfg, observer: observer}, nil
}

// Send hands m to the server, for all the recipients or none. A nil error means
// that the server took the message, not that it was delivered.
func (c *Client) Send(ctx context.Context, m Message) error {
	return c.observer.Send(ctx, func(ctx context.Context) error {
		e, err := m.encode(c.cfg.From, time.Now())
		if err != nil {
			return fmt.Errorf("%w: %w", noti.ErrRejected, err)
		}
		ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
		defer cancel()
		if err := c.deliver(ctx, e); err != nil {
			if ctx.Err() != nil { // the connection was closed for it
				return fmt.Errorf("%w: %w", context.Cause(ctx), err)
			}
			return classify(err)
		}
		return nil
	})
}

// classify marks the permanent failures of SMTP, the 5xx replies.
func classify(err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) && reply.Code >= 500 {
		return fmt.Errorf("%w: %w", noti.ErrRejected, err)
	}
	return err
}

func (c *Client) deliver(ctx context.Context, e envelope) error {
	var d net.Dialer
	raw, err := d.DialContext(ctx, "tcp", net.JoinHostPort(c.cfg.Host, strconv.Itoa(c.cfg.Port)))
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer raw.Close()
	// net/smtp knows no context: closing the connection ends its call.
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()

	tlsConfig := &tls.Config{ServerName: c.cfg.Host, RootCAs: c.roots, MinVersion: tls.VersionTLS12}
	conn := raw
	if c.cfg.TLS == TLSImplicit {
		conn = tls.Client(raw, tlsConfig)
	}
	s, err := smtp.NewClient(conn, c.cfg.Host)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	if err := s.Hello(hostname()); err != nil {
		return fmt.Errorf("hello: %w", err)
	}
	if c.cfg.TLS == TLSStartTLS {
		if err := s.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("starttls: %w", err)
		}
	}
	if c.cfg.Username != "" {
		if err := s.Auth(smtp.PlainAuth("", c.cfg.Username, c.cfg.Password.Reveal(), c.cfg.Host)); err != nil {
			return fmt.Errorf("login: %w", err)
		}
	}

	if err := s.Mail(e.from); err != nil {
		return fmt.Errorf("sender: %w", err)
	}
	for _, to := range e.to {
		if err := s.Rcpt(to); err != nil {
			return fmt.Errorf("recipient: %w", err)
		}
	}
	w, err := s.Data()
	if err != nil {
		return fmt.Errorf("data: %w", err)
	}
	if _, err := w.Write(e.data); err != nil {
		return fmt.Errorf("data: %w", err)
	}
	if err := w.Close(); err != nil { // the server accepts the message here
		return fmt.Errorf("data: %w", err)
	}
	// The message is sent: neither wait for a slow answer to QUIT, nor return an
	// error that would cause a second one.
	_ = raw.SetDeadline(time.Now().Add(quitTimeout))
	_ = s.Quit()
	return nil
}

// quitTimeout bounds the polite end of a session.
const quitTimeout = time.Second

// hostname is how the client introduces itself: servers may refuse the default
// of net/smtp, localhost.
func hostname() string {
	name, err := os.Hostname()
	if err != nil || name == "" {
		return "localhost"
	}
	return name
}
