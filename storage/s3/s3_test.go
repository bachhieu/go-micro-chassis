package s3

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/chassistest"
	"github.com/bachhieu/go-micro-chassis/config"
)

func TestMain(m *testing.M) { chassistest.VerifyTestMain(m) }

const secretKey = "test-secret-key"

// fakeS3 keeps the objects of the bucket media in memory.
type fakeS3 struct {
	mu      sync.Mutex
	objects map[string]fakeObject // guarded by mu
}

type fakeObject struct {
	body   []byte
	header http.Header
}

func newFakeS3(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(&fakeS3{objects: map[string]fakeObject{}})
	t.Cleanup(srv.Close)
	return srv.URL
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	object, found := f.objects[key]
	switch {
	case bucket != "media":
		fail(w, http.StatusNotFound, "NoSuchBucket")
	case r.Method == http.MethodHead && key == "": // HeadBucket
	case r.Method == http.MethodGet && key == "":
		f.list(w, r.URL.Query())
	case r.Method == http.MethodPost && r.URL.Query().Has("delete"):
		f.delete(w, r)
	case r.Method == http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		f.objects[key] = fakeObject{body: body, header: r.Header.Clone()}
	case !found:
		fail(w, http.StatusNotFound, "NoSuchKey")
	default:
		for name, values := range object.header {
			if name == "Content-Type" || name == "Cache-Control" || strings.HasPrefix(name, "X-Amz-Meta-") {
				w.Header()[name] = values
			}
		}
		w.Header().Set("ETag", `"1"`)
		w.Header().Set("Content-Length", fmt.Sprint(len(object.body)))
		_, _ = w.Write(object.body)
	}
}

// list answers one object per page.
func (f *fakeS3) list(w http.ResponseWriter, q url.Values) {
	var keys []string
	for key := range f.objects {
		if strings.HasPrefix(key, q.Get("prefix")) && key > q.Get("continuation-token") {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	_, _ = fmt.Fprintf(w, `<ListBucketResult><IsTruncated>%v</IsTruncated>`, len(keys) > 1)
	if len(keys) > 0 {
		_, _ = fmt.Fprintf(w, `<NextContinuationToken>%s</NextContinuationToken><Contents><Key>%s</Key><Size>%d</Size></Contents>`,
			keys[0], keys[0], len(f.objects[keys[0]].body))
	}
	_, _ = io.WriteString(w, `</ListBucketResult>`)
}

// delete refuses the key "locked".
func (f *fakeS3) delete(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Object []struct{ Key string }
	}
	_ = xml.NewDecoder(r.Body).Decode(&in)
	_, _ = io.WriteString(w, `<DeleteResult>`)
	for _, o := range in.Object {
		if o.Key == "locked" {
			_, _ = io.WriteString(w, `<Error><Key>locked</Key><Code>AccessDenied</Code><Message>no</Message></Error>`)
			continue
		}
		delete(f.objects, o.Key)
	}
	_, _ = io.WriteString(w, `</DeleteResult>`)
}

func fail(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<Error><Code>%s</Code></Error>`, code)
}

func testConfig(endpoint string) ClientConfig {
	cfg := DefaultClientConfig()
	cfg.Bucket, cfg.Endpoint, cfg.PathStyle = "media", endpoint, true
	cfg.AccessKeyID, cfg.SecretAccessKey = "test", secretKey
	return cfg
}

func newClient(t *testing.T, cfg ClientConfig) *Client {
	t.Helper()
	c, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestUploadedObjectIsDownloaded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := newClient(t, testConfig(newFakeS3(t)))
	tests := []struct {
		key      string
		opts     UploadOptions
		wantType string
	}{
		{"a/photo.PNG", UploadOptions{Metadata: map[string]string{"owner": "42"}}, "image/png"},
		{"a/noext", UploadOptions{}, "application/octet-stream"},
		{"a/page.html", UploadOptions{ContentType: "text/plain", CacheControl: "no-store"}, "text/plain"},
	}
	for _, tt := range tests {
		// Not a Seeker: the size is not known in advance.
		if err := c.Upload(ctx, tt.key, io.MultiReader(strings.NewReader("con"), strings.NewReader("tent")), tt.opts); err != nil {
			t.Fatal(err)
		}
		body, info, err := c.Download(ctx, tt.key)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(body)
		if err := errors.Join(err, body.Close()); err != nil || string(got) != "content" {
			t.Errorf("%s: content = %q, %v", tt.key, got, err)
		}
		head, err := c.Info(ctx, tt.key)
		if err != nil {
			t.Fatal(err)
		}
		for name, i := range map[string]ObjectInfo{"Download": info, "Info": head} {
			if i.Key != tt.key || i.Size != 7 || i.ContentType != tt.wantType || i.Metadata["owner"] != tt.opts.Metadata["owner"] {
				t.Errorf("%s: %s = %+v", tt.key, name, i)
			}
		}
	}
}

func TestMissingObjectIsErrObjectNotFound(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	endpoint := newFakeS3(t)
	c := newClient(t, testConfig(endpoint))
	if _, _, err := c.Download(ctx, "none"); !errors.Is(err, ErrObjectNotFound) {
		t.Errorf("Download = %v, want ErrObjectNotFound", err)
	}
	if _, err := c.Info(ctx, "none"); !errors.Is(err, ErrObjectNotFound) {
		t.Errorf("Info = %v, want ErrObjectNotFound", err)
	}

	cfg := testConfig(endpoint)
	cfg.Bucket = "other"
	c = newClient(t, cfg)
	if _, _, err := c.Download(ctx, "none"); err == nil || errors.Is(err, ErrObjectNotFound) {
		t.Errorf("Download from a missing bucket = %v, want another error than ErrObjectNotFound", err)
	}
	if err := c.Check(ctx); err == nil {
		t.Error("Check of a missing bucket did not fail")
	}
}

func TestListAndDelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := newClient(t, testConfig(newFakeS3(t)))
	for _, key := range []string{"a/1", "a/2", "a/3", "b/1", "locked"} {
		if err := c.Upload(ctx, key, strings.NewReader("x"), UploadOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	list := func(prefix string, limit int) (keys []string) {
		for o, err := range c.List(ctx, prefix) {
			if err != nil {
				t.Fatal(err)
			}
			if keys = append(keys, o.Key); len(keys) == limit {
				break
			}
		}
		return keys
	}
	if got := list("a/", 0); !slices.Equal(got, []string{"a/1", "a/2", "a/3"}) {
		t.Errorf("List = %v", got)
	}
	if got := list("a/", 2); !slices.Equal(got, []string{"a/1", "a/2"}) {
		t.Errorf("List stopped after two = %v", got)
	}
	if err := c.Delete(ctx); err != nil {
		t.Errorf("Delete of nothing = %v", err)
	}
	if err := c.Delete(ctx, "a/1", "locked", "a/2", "none"); err == nil || !strings.Contains(err.Error(), "media/locked: AccessDenied") {
		t.Errorf("Delete = %v, want an error that names locked", err)
	}
	if got := list("", 0); !slices.Equal(got, []string{"a/3", "b/1", "locked"}) {
		t.Errorf("left = %v", got)
	}
	cfg := testConfig(newFakeS3(t))
	cfg.Bucket = "other"
	for _, err := range newClient(t, cfg).List(ctx, "") {
		if err == nil {
			t.Error("List of a missing bucket did not fail")
		}
	}
}

func TestPresignedURL(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cfg := testConfig("http://files.example.com")
	cfg.PresignExpiry = time.Hour
	c := newClient(t, cfg)
	get, err := c.PresignGet(ctx, "a/b c.png")
	if err != nil {
		t.Fatal(err)
	}
	put, err := c.PresignPut(ctx, "a/b c.png", "image/png")
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string]string{"get": get, "put": put} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		if u.Host != "files.example.com" || u.Path != "/media/a/b c.png" || q.Get("X-Amz-Expires") != "3600" || q.Get("X-Amz-Signature") == "" {
			t.Errorf("%s: URL = %s", name, raw)
		}
		if strings.Contains(strings.ToLower(raw), "checksum") || strings.Contains(raw, secretKey) {
			t.Errorf("%s: URL holds a checksum or the secret: %s", name, raw)
		}
		if signed := strings.Contains(q.Get("X-Amz-SignedHeaders"), "content-type"); signed != (name == "put") {
			t.Errorf("%s: content type signed = %v", name, signed)
		}
	}
	if _, err := c.PresignPut(ctx, "a", ""); err == nil {
		t.Error("PresignPut without a content type did not fail")
	}
}

func TestPresignedURLForAWSHasNoChecksum(t *testing.T) {
	t.Parallel()
	cfg := testConfig("")
	cfg.PathStyle = false
	put, err := newClient(t, cfg).PresignPut(context.Background(), "a", "image/png")
	if err != nil || !strings.HasPrefix(put, "https://media.s3.") || strings.Contains(strings.ToLower(put), "checksum") {
		t.Errorf("PresignPut = %s, %v", put, err)
	}
}

func TestSlowServerTimesOut(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	cfg := testConfig(srv.URL)
	cfg.ResponseTimeout = 10 * time.Millisecond
	if err := newClient(t, cfg).Check(context.Background()); err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Errorf("Check = %v, want a timeout", err)
	}
}

func TestValidateRefusesBadConfig(t *testing.T) {
	t.Parallel()
	if err := testConfig("http://minio:9000").Validate(); err != nil {
		t.Errorf("good config: %v", err)
	}
	for name, change := range map[string]func(*ClientConfig){
		"bucket is required":                         func(c *ClientConfig) { c.Bucket = "" },
		"region is required":                         func(c *ClientConfig) { c.Region = "" },
		"go together":                                func(c *ClientConfig) { c.AccessKeyID = "" },
		"are required with endpoint":                 func(c *ClientConfig) { c.AccessKeyID, c.SecretAccessKey = "", "" },
		"endpoint must be":                           func(c *ClientConfig) { c.Endpoint = "minio:9000" },
		"response_timeout must be > 0":               func(c *ClientConfig) { c.ResponseTimeout = 0 },
		"presign_expiry must be between 1s and 168h": func(c *ClientConfig) { c.PresignExpiry = 169 * time.Hour },
	} {
		cfg := testConfig("http://minio:9000")
		change(&cfg)
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), secretKey) {
			t.Errorf("error = %v, want %q", err, name)
		}
	}
}

// setConfig replaces the process config: its tests are not parallel.
func setConfig(t *testing.T, endpoint, bucket string) {
	t.Helper()
	c, err := config.New(config.WithOverrides(map[string]any{"storage": map[string]any{"s3": map[string]any{"media": map[string]any{
		"bucket": bucket, "endpoint": endpoint, "path_style": true, "access_key_id": "test", "secret_access_key": secretKey,
	}}}}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(config.ReplaceCfg(c))
}

func TestModuleContract(t *testing.T) {
	setConfig(t, newFakeS3(t), "media")
	chassistest.RunModuleContract(t, func(testing.TB) app.Module { return Module() })
}

func TestGetClient(t *testing.T) {
	ctx := context.Background()
	setConfig(t, newFakeS3(t), "media")
	if _, err := GetClient("media"); !errors.Is(err, ErrClientNotReady) {
		t.Errorf("before Init: %v, want ErrClientNotReady", err)
	}
	if err := Module().Init(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Module().Stop(ctx) })
	c, err := GetClient("media")
	if err != nil || c.Bucket() != "media" || c.API() == nil {
		t.Fatalf("GetClient = %v, %v", c, err)
	}
	if err := c.Upload(ctx, "a", bytes.NewReader(nil), UploadOptions{}); err != nil {
		t.Errorf("Upload of an empty file = %v", err)
	}
	if _, err := GetClient("other"); !errors.Is(err, ErrClientNotFound) {
		t.Errorf("unknown name: %v, want ErrClientNotFound", err)
	}
}

func TestInitFailsWithoutBucket(t *testing.T) {
	setConfig(t, newFakeS3(t), "other")
	if err := Module().Init(context.Background()); err == nil || !strings.Contains(err.Error(), `bucket "other"`) {
		t.Errorf("Init = %v, want an error that names the bucket", err)
	}
}
