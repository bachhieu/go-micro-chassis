package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPostDoesNotFollowOrQuoteRedirects(t *testing.T) {
	t.Parallel()
	for _, location := range []string{"/moved/s3cret", "http://x:bad/s3cret"} {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusTemporaryRedirect)
		}))
		status, _, err := Post(t.Context(), NewClient(5*time.Second), srv.URL+"/s3cret", nil, "x")
		srv.Close()
		if status != http.StatusTemporaryRedirect || err != nil || calls != 1 {
			t.Errorf("%s: status %d, %v, %d calls; want the redirect itself", location, status, err, calls)
		}
	}
}

func TestPostErrorsDoNotQuoteTheURL(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"http://127.0.0.1:1/s3cret", "http://x:bad/s3cret", "ftp://x/s3cret"} {
		_, _, err := Post(t.Context(), NewClient(5*time.Second), target, nil, "x")
		if err == nil || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: %v; want an error without the URL", target, err)
		}
	}
}

func TestPostKeepsASuccessWhoseBodyIsCut(t *testing.T) {
	t.Parallel()
	for _, want := range []int{http.StatusOK, http.StatusBadGateway} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(want)
			_, _ = w.Write([]byte(`{"ok":true,`))
		}))
		status, _, err := Post(t.Context(), NewClient(5*time.Second), srv.URL, nil, "x")
		srv.Close()
		if status != want || (err == nil) != Success(want) {
			t.Errorf("status %d, %v; want %d", status, err, want)
		}
	}
}
