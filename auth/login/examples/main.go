// Command examples shows both steps of a login with GitHub: where the browser is
// sent, and how a callback that does not belong to this browser is refused. It
// does not connect to GitHub.
//
//	go run ./auth/login/examples
package main

import (
	"context"
	"net/url"
	"os"

	"github.com/bachhieu/go-micro-chassis/auth/login"
	"github.com/bachhieu/go-micro-chassis/logger"
)

func main() {
	ctx := context.Background()
	// A service registers login.Module() and calls login.GetClient("github")
	// instead: its clients are in the config.
	cfg := login.DefaultClientConfig()
	cfg.Provider = login.ProviderGitHub
	cfg.ClientID, cfg.ClientSecret = "example", "example"
	cfg.RedirectURL = "http://localhost:3000/login/github/callback"
	github, err := login.New(ctx, "github", cfg)
	if err != nil {
		logger.Error(ctx, "example failed", "err", err)
		os.Exit(1)
	}
	defer github.Close()

	location, cookie := github.Start()
	logger.Info(ctx, "send the browser to", "location", location, "cookie", cookie.Name)

	_, err = github.Finish(ctx, cookie.Value, url.Values{"state": {"of another login"}, "code": {"x"}})
	logger.Info(ctx, "callback refused", "err", err)
}
