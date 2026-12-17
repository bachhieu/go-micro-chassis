// Command examples calls a payment service, played by a server in the same
// process, for a payment that exists and for one that does not.
//
//	go run ./client/http/examples
package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"

	httpclient "github.com/bachhieu/go-micro-chassis/client/http"
	"github.com/bachhieu/go-micro-chassis/contract"
	"github.com/bachhieu/go-micro-chassis/logger"
	httpserver "github.com/bachhieu/go-micro-chassis/transport/http"
)

var (
	errNoSuchPayment   = contract.NotFound(404101, "payment not found")     // of the payment service
	errPaymentNotFound = contract.NotFound(404001, "the order is not paid") // of this service
)

type payment struct {
	ID     string `json:"id"`
	Amount int    `json:"amount"`
}

func main() {
	ctx := context.Background()
	if err := run(ctx); err != nil {
		logger.Error(ctx, "example failed", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	srv := httptest.NewServer(httpserver.HandlerFunc(servePayment))
	defer srv.Close()

	// A service registers httpclient.Module() and calls
	// httpclient.GetClient("payment") instead: its clients are in the config.
	cfg := httpclient.DefaultClientConfig()
	cfg.BaseURL = srv.URL
	client, err := httpclient.New("payment", cfg) //nolint:contextcheck // it does nothing that ctx could stop
	if err != nil {
		return err //nolint:wrapcheck // an example
	}
	defer client.Close()

	for _, id := range []string{"1", "2"} {
		p, err := find(ctx, client, id)
		logger.Info(ctx, "payment", "id", id, "amount", p.Amount, "err", err)
	}
	return nil
}

// find turns the error that means something to this service into its own.
func find(ctx context.Context, client *httpclient.Client, id string) (payment, error) {
	var p payment
	err := client.Get(ctx, "/payments/"+id, &p)
	if httpclient.StatusOf(err) == http.StatusNotFound {
		return p, errPaymentNotFound.Wrap(err)
	}
	return p, err //nolint:wrapcheck // it names the client and the request
}

func servePayment(w http.ResponseWriter, r *http.Request) error {
	if r.URL.Path != "/payments/1" {
		return errNoSuchPayment
	}
	return httpserver.OK(w, payment{ID: "1", Amount: 250})
}
