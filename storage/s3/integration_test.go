//go:build integration

package s3

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/bachhieu/go-micro-chassis/config"
)

// TestIntegrationMinIO runs against a real server: make dev-up, then
// make test-integration. It is skipped when CHASSIS_TEST_S3_ENDPOINT is empty.
func TestIntegrationMinIO(t *testing.T) {
	endpoint := os.Getenv("CHASSIS_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("CHASSIS_TEST_S3_ENDPOINT not set; run make dev-up and make test-integration")
	}
	ctx := context.Background()
	cfg := testConfig(endpoint)
	cfg.Bucket = "chassis-it-" + strings.ToLower(rand.Text()[:8])
	cfg.AccessKeyID = os.Getenv("CHASSIS_TEST_S3_ACCESS_KEY")
	cfg.SecretAccessKey = config.Secret(os.Getenv("CHASSIS_TEST_S3_SECRET_KEY"))
	c := newClient(t, cfg)
	if _, err := c.API().CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: &cfg.Bucket}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for o, err := range c.List(ctx, "") {
			if err == nil {
				_ = c.Delete(ctx, o.Key)
			}
		}
		_, _ = c.API().DeleteBucket(ctx, &awss3.DeleteBucketInput{Bucket: &cfg.Bucket})
	})
	if err := c.Check(ctx); err != nil {
		t.Fatal(err)
	}

	// One request, then several parts.
	for key, size := range map[string]int{"small.png": 10, "big.bin": 20 << 20} {
		want := bytes.Repeat([]byte("x"), size)
		if err := c.Upload(ctx, key, io.MultiReader(bytes.NewReader(want)), UploadOptions{Metadata: map[string]string{"owner": "42"}}); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		body, info, err := c.Download(ctx, key)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		got, err := io.ReadAll(body)
		if err := errors.Join(err, body.Close()); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: got %d bytes, %v; want %d", key, len(got), err, size)
		}
		if info.Size != int64(size) || info.Metadata["owner"] != "42" || info.ContentType != contentType(key, "") {
			t.Errorf("%s: info = %+v", key, info)
		}
	}

	// An upload that fails half-way stores nothing.
	broken := io.MultiReader(bytes.NewReader(make([]byte, 20<<20)), brokenReader{})
	if err := c.Upload(ctx, "broken", broken, UploadOptions{}); !errors.Is(err, errBroken) {
		t.Errorf("Upload of a broken body = %v, want errBroken", err)
	}
	if _, err := c.Info(ctx, "broken"); !errors.Is(err, ErrObjectNotFound) {
		t.Errorf("Info = %v, want ErrObjectNotFound", err)
	}

	put, err := c.PresignPut(ctx, "presigned.txt", "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := request(t, http.MethodPut, put, "text/html", "hello"); status != http.StatusForbidden {
		t.Errorf("PUT with another content type = %d, want 403", status)
	}
	if status, body := request(t, http.MethodPut, put, "text/plain", "hello"); status != http.StatusOK {
		t.Errorf("PUT = %d %s", status, body)
	}
	get, err := c.PresignGet(ctx, "presigned.txt")
	if err != nil {
		t.Fatal(err)
	}
	if status, body := request(t, http.MethodGet, get, "", ""); status != http.StatusOK || body != "hello" {
		t.Errorf("GET = %d %q, want hello", status, body)
	}

	if err := c.Delete(ctx, "small.png", "big.bin", "none"); err != nil {
		t.Errorf("Delete = %v", err)
	}
	var left []string
	for o, err := range c.List(ctx, "") {
		if err != nil {
			t.Fatal(err)
		}
		left = append(left, o.Key)
	}
	if len(left) != 1 || left[0] != "presigned.txt" {
		t.Errorf("left = %v", left)
	}
}

var errBroken = errors.New("broken")

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errBroken }

// request sends what a browser would.
func request(t *testing.T, method, url, contentType, body string) (status int, answer string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}
