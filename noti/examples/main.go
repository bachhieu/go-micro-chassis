// Command examples registers the mail channel, sends one email through
// GetClient and shuts down. Start Mailpit first to read the email on
// http://127.0.0.1:8025; without it the example logs the error.
//
//	docker run --rm -p 1025:1025 -p 8025:8025 axllent/mailpit
//	go run ./noti/examples
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"html/template"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/noti"
	"github.com/bachhieu/go-micro-chassis/noti/mail"
)

var shipped = template.Must(template.New("shipped").Parse(`<p>Hello {{.Name}}, order <b>{{.Order}}</b> is on its way.</p>`))

func main() {
	_ = flag.Set("config", "noti/examples/config.yaml") // the default; --config wins
	a := app.Instance()
	_ = a.RegisterOptional(mail.Module()) // the service runs without it

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	<-a.Running()

	err := notify(ctx)
	switch {
	case errors.Is(err, noti.ErrRejected):
		logger.Error(ctx, "mail dropped: a retry cannot help", "err", err)
	case err != nil:
		logger.Warn(ctx, "mail not sent: retry later", "err", err)
	default:
		logger.Info(ctx, "mail sent")
	}
	cancel() // as SIGTERM
	logger.Info(context.Background(), "run returned", "err", <-done)
}

// notify is what a worker task or a message handler does.
func notify(ctx context.Context) error {
	mailer, err := mail.GetClient("default")
	if err != nil {
		return fmt.Errorf("get mail client: %w", err)
	}
	err = mailer.Send(ctx, mail.Message{
		To:          []string{"Ann <ann@example.com>"},
		Subject:     "Đơn hàng đã gửi",
		Text:        "Your order is on its way.",
		Template:    shipped,
		Data:        map[string]string{"Name": "<Ann>", "Order": "A-1"},
		Attachments: []mail.Attachment{{Name: "hóa đơn.txt", Content: []byte("total: 10")}},
	})
	if err != nil {
		return fmt.Errorf("notify shipped: %w", err)
	}
	return nil
}
