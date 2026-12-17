// Command examples registers the S3 module as an optional one, stores a file,
// reads it back and makes a download link. Without MinIO on 127.0.0.1:19000
// (make dev-up), the app runs degraded and GetClient reports the client is not
// ready.
//
//	go run ./storage/s3/examples
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/logger"
	"github.com/bachhieu/go-micro-chassis/storage/s3"
)

func main() {
	if _, ok := os.LookupEnv("ORDERS_S3_SECRET_KEY"); !ok { // the platform sets it in production
		_ = os.Setenv("ORDERS_S3_SECRET_KEY", "chassis-secret")
	}
	_ = flag.Set("config", "storage/s3/examples/config.yaml") // the default; --config wins
	a := app.Instance(app.WithName("orders"), app.WithDrainDelay(0))
	_ = a.RegisterOptional(s3.Module())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	<-a.Running()

	if err := invoice(context.Background()); err != nil {
		logger.Warn(context.Background(), "no invoice", "err", err)
	}
	cancel() // as SIGTERM
	logger.Info(context.Background(), "run returned", "err", <-done)
}

// invoice is what a handler does: get the client by name, then use it.
func invoice(ctx context.Context) error {
	files, err := s3.GetClient("media")
	if err != nil {
		return err
	}
	if err := files.Upload(ctx, "invoices/42.txt", strings.NewReader("total: 10"), s3.UploadOptions{}); err != nil {
		return err
	}
	body, info, err := files.Download(ctx, "invoices/42.txt")
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	text, err := io.ReadAll(body)
	if err != nil {
		return fmt.Errorf("read invoice: %w", err)
	}
	logger.Info(ctx, "downloaded", "text", string(text), "type", info.ContentType)
	link, err := files.PresignGet(ctx, "invoices/42.txt")
	if err != nil {
		return err
	}
	logger.Info(ctx, "anyone can download it for 15 minutes", "link", link)
	return files.Delete(ctx, "invoices/42.txt")
}
