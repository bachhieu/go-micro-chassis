package s3

import (
	"errors"
	"net/url"
	"time"

	"github.com/bachhieu/go-micro-chassis/config"
)

// section is the config section of the module.
const section = "storage.s3"

// maxPresignExpiry is the longest that S3 lets a presigned URL live.
const maxPresignExpiry = 7 * 24 * time.Hour

// ClientConfig is the config of one client, storage.s3.<name>. A client uses one
// bucket.
type ClientConfig struct {
	// Bucket is the bucket of the client. It must exist. Required.
	Bucket string `koanf:"bucket"`
	// Region is the region of the bucket.
	Region string `koanf:"region"`
	// Endpoint is the URL of a server other than AWS, such as
	// http://minio:9000. A presigned URL starts with it, so whoever opens the URL
	// must be able to reach it.
	Endpoint string `koanf:"endpoint"`
	// PathStyle puts the bucket into the path, https://host/bucket/key, and not
	// into the host name. MinIO needs it.
	PathStyle bool `koanf:"path_style"`
	// AccessKeyID and SecretAccessKey are the login. Without both, the SDK looks
	// for one itself, such as the IAM role of the pod; not with an endpoint.
	AccessKeyID     string        `koanf:"access_key_id"`
	SecretAccessKey config.Secret `koanf:"secret_access_key"`
	// ResponseTimeout is how long the server may take to answer once it has the
	// request. The time to send or to read a body is only bounded by the context.
	ResponseTimeout time.Duration `koanf:"response_timeout"`
	// PresignExpiry is how long a presigned URL works, at most 7 days.
	PresignExpiry time.Duration `koanf:"presign_expiry"`
}

// DefaultClientConfig returns the values a client gets for the keys its section
// does not set: region us-east-1, a response timeout of 30s and presigned URLs
// that work for 15m.
func DefaultClientConfig() ClientConfig {
	return ClientConfig{
		Region:          "us-east-1",
		ResponseTimeout: 30 * time.Second,
		PresignExpiry:   15 * time.Minute,
	}
}

// Validate reports a config that cannot work.
func (c ClientConfig) Validate() error {
	var errs []error
	if c.Bucket == "" {
		errs = append(errs, errors.New("bucket is required"))
	}
	if c.Region == "" {
		errs = append(errs, errors.New("region is required"))
	}
	if (c.AccessKeyID == "") != (c.SecretAccessKey == "") {
		errs = append(errs, errors.New("access_key_id and secret_access_key go together"))
	}
	if c.Endpoint != "" {
		u, err := url.Parse(c.Endpoint)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
			errs = append(errs, errors.New("endpoint must be a URL such as http://minio:9000"))
		}
		if c.AccessKeyID == "" {
			errs = append(errs, errors.New("access_key_id and secret_access_key are required with endpoint"))
		}
	}
	if c.ResponseTimeout <= 0 {
		errs = append(errs, errors.New("response_timeout must be > 0"))
	}
	if c.PresignExpiry < time.Second || c.PresignExpiry > maxPresignExpiry {
		errs = append(errs, errors.New("presign_expiry must be between 1s and 168h"))
	}
	return errors.Join(errs...)
}
