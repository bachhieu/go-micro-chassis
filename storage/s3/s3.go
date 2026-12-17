// Package s3 stores files in Amazon S3 or in a server with the same API, such as
// MinIO. It is a module with named clients, one bucket each, from the section
// storage.s3.<name>:
//
//	_ = a.Register(s3.Module())
//
//	// after the app has started:
//	media, err := s3.GetClient("media")
//	if err != nil {
//		return err
//	}
//	err = media.Upload(ctx, "avatars/42.png", file, s3.UploadOptions{})
//
// A browser can upload and download without passing through the service, with the
// URL of PresignPut and PresignGet.
//
// Init and the health check ask for the bucket (HeadBucket), which needs the
// permission s3:ListBucket. The same permission is what makes S3 answer "not
// found", and not "forbidden", for an object that is missing.
//
// Each request makes a client span and is measured in
// http_client_request_duration_seconds, through the global providers.
package s3

import (
	"context"
	"fmt"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/bachhieu/go-micro-chassis/app"
	"github.com/bachhieu/go-micro-chassis/config"
	"github.com/bachhieu/go-micro-chassis/internal/clients"
)

// Errors of GetClient. Match them with errors.Is.
var (
	// ErrClientNotFound means no client of that name is configured.
	ErrClientNotFound = clients.ErrNotFound
	// ErrClientNotReady means the module has not finished Init, or has stopped.
	ErrClientNotReady = clients.ErrNotReady
)

// manager holds the clients of the process (ADR 0003).
var manager = clients.New[*Client](section, "storage", opener{})

// Module returns the module to register, before what uses its clients.
func Module() app.Module { return manager }

// GetClient returns the client of that name, ErrClientNotReady or
// ErrClientNotFound.
func GetClient(name string) (*Client, error) { return manager.Client(name) }

// Client stores objects in one bucket. It is safe for concurrent use.
type Client struct {
	cfg       ClientConfig
	transport *http.Transport
	api       *awss3.Client
	transfer  *transfermanager.Client
	presign   *awss3.PresignClient
}

// New returns a client. It does not connect: Check does.
func New(ctx context.Context, cfg ClientConfig) (*Client, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = cfg.ResponseTimeout
	httpClient := &http.Client{
		Transport: otelhttp.NewTransport(transport),
		// A signed request is not valid at another address.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	awsCfg := aws.Config{Region: cfg.Region, HTTPClient: httpClient}
	if cfg.AccessKeyID != "" {
		awsCfg.Credentials = credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey.Reveal(), "")
	} else {
		var err error
		awsCfg, err = awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(cfg.Region), awsconfig.WithHTTPClient(httpClient))
		if err != nil {
			return nil, fmt.Errorf("find credentials: %w", err)
		}
	}

	api := awss3.NewFromConfig(awsCfg, func(o *awss3.Options) {
		o.UsePathStyle = cfg.PathStyle
		if cfg.Endpoint != "" {
			o.BaseEndpoint = &cfg.Endpoint
			// Not every server knows the checksums that the SDK adds for AWS.
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
			o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		}
	})
	return &Client{
		cfg:       cfg,
		transport: transport,
		api:       api,
		transfer: transfermanager.New(api, func(o *transfermanager.Options) {
			o.RequestChecksumCalculation = api.Options().RequestChecksumCalculation
			o.FailTimeout = cfg.ResponseTimeout // to delete the parts of a canceled upload
		}),
		// The checksum would be the one of an empty body.
		presign: awss3.NewPresignClient(api, awss3.WithPresignClientFromClientOptions(func(o *awss3.Options) {
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		})),
	}, nil
}

// API returns the client of the AWS SDK, for what this package does not do.
func (c *Client) API() *awss3.Client { return c.api }

// Bucket returns the bucket of the client.
func (c *Client) Bucket() string { return c.cfg.Bucket }

// Check reports whether the bucket exists and the login may use it.
func (c *Client) Check(ctx context.Context) error {
	if _, err := c.api.HeadBucket(ctx, &awss3.HeadBucketInput{Bucket: &c.cfg.Bucket}); err != nil {
		return fmt.Errorf("bucket %q: %w", c.cfg.Bucket, err)
	}
	return nil
}

// Close closes the idle connections.
func (c *Client) Close() { c.transport.CloseIdleConnections() }

// opener creates the clients of the module.
type opener struct{}

func (opener) Open(ctx context.Context, _, section string) (*Client, error) {
	cfg := DefaultClientConfig()
	if err := config.UnmarshalKey(section, &cfg); err != nil {
		return nil, err
	}
	c, err := New(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := c.Check(ctx); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (opener) Check(ctx context.Context, c *Client) error { return c.Check(ctx) }

func (opener) Close(c *Client) { c.Close() }
