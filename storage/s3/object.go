package s3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// deleteBatch is how many keys S3 deletes in one request.
const deleteBatch = 1000

// ErrObjectNotFound means the bucket has no object with that key.
var ErrObjectNotFound = errors.New("s3: object not found")

// ObjectInfo describes an object.
type ObjectInfo struct {
	Key          string
	Size         int64
	ETag         string // changes when the content does
	LastModified time.Time
	// ContentType and Metadata are empty in the results of List.
	ContentType string
	Metadata    map[string]string // the keys are in lower case
}

// UploadOptions are the optional settings of Upload.
type UploadOptions struct {
	// ContentType is what a browser is told the file is. Empty takes it from the
	// extension of the key, and else application/octet-stream.
	ContentType string
	// CacheControl is the Cache-Control header of the downloads.
	CacheControl string
	// Metadata is kept with the object. ASCII only.
	Metadata map[string]string
}

// Upload stores body under key and replaces what was there. It reads body until
// io.EOF, and sends more than 16 MiB in parts of 8 MiB, several at once. After an
// error nothing is stored.
//
// S3 does not check the content. When it comes from a user, choose the key and
// the ContentType yourself: a file served as text/html runs its scripts.
func (c *Client) Upload(ctx context.Context, key string, body io.Reader, opts UploadOptions) error {
	in := &transfermanager.UploadObjectInput{
		Bucket:      &c.cfg.Bucket,
		Key:         &key,
		Body:        body,
		ContentType: aws.String(contentType(key, opts.ContentType)),
		Metadata:    opts.Metadata,
	}
	if opts.CacheControl != "" {
		in.CacheControl = &opts.CacheControl
	}
	if _, err := c.transfer.UploadObject(ctx, in); err != nil {
		return c.wrap("upload", key, err)
	}
	return nil
}

// Download returns the content of key and its description. Close the content
// when done with it. The error is ErrObjectNotFound when there is no such object.
func (c *Client) Download(ctx context.Context, key string) (io.ReadCloser, ObjectInfo, error) {
	out, err := c.api.GetObject(ctx, &awss3.GetObjectInput{Bucket: &c.cfg.Bucket, Key: &key})
	if err != nil {
		return nil, ObjectInfo{}, c.wrap("download", key, err)
	}
	return out.Body, ObjectInfo{
		Key:          key,
		Size:         aws.ToInt64(out.ContentLength),
		ETag:         aws.ToString(out.ETag),
		LastModified: aws.ToTime(out.LastModified),
		ContentType:  aws.ToString(out.ContentType),
		Metadata:     out.Metadata,
	}, nil
}

// Info returns the description of key without its content. The error is
// ErrObjectNotFound when there is no such object.
func (c *Client) Info(ctx context.Context, key string) (ObjectInfo, error) {
	out, err := c.api.HeadObject(ctx, &awss3.HeadObjectInput{Bucket: &c.cfg.Bucket, Key: &key})
	if err != nil {
		return ObjectInfo{}, c.wrap("info", key, err)
	}
	return ObjectInfo{
		Key:          key,
		Size:         aws.ToInt64(out.ContentLength),
		ETag:         aws.ToString(out.ETag),
		LastModified: aws.ToTime(out.LastModified),
		ContentType:  aws.ToString(out.ContentType),
		Metadata:     out.Metadata,
	}, nil
}

// Delete deletes the objects. A key that does not exist is not an error. When
// some fail, the others are deleted, and the error names those that are left.
func (c *Client) Delete(ctx context.Context, keys ...string) error {
	var errs []error
	for start := 0; start < len(keys); start += deleteBatch {
		batch := keys[start:min(start+deleteBatch, len(keys))]
		ids := make([]types.ObjectIdentifier, len(batch))
		for i := range batch {
			ids[i].Key = &batch[i]
		}
		out, err := c.api.DeleteObjects(ctx, &awss3.DeleteObjectsInput{
			Bucket: &c.cfg.Bucket,
			Delete: &types.Delete{Objects: ids, Quiet: aws.Bool(true)},
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("s3: delete %d objects from %q: %w", len(batch), c.cfg.Bucket, err))
			continue
		}
		for _, e := range out.Errors {
			errs = append(errs, fmt.Errorf("s3: delete %s/%s: %s: %s",
				c.cfg.Bucket, aws.ToString(e.Key), aws.ToString(e.Code), aws.ToString(e.Message)))
		}
	}
	return errors.Join(errs...)
}

// List returns the objects whose key starts with prefix, in the order of their
// keys. It asks S3 for 1000 at a time, as the loop goes on. An error ends it:
//
//	for object, err := range media.List(ctx, "avatars/") {
//		if err != nil {
//			return err
//		}
//		...
//	}
func (c *Client) List(ctx context.Context, prefix string) iter.Seq2[ObjectInfo, error] {
	return func(yield func(ObjectInfo, error) bool) {
		pages := awss3.NewListObjectsV2Paginator(c.api, &awss3.ListObjectsV2Input{Bucket: &c.cfg.Bucket, Prefix: &prefix})
		for pages.HasMorePages() {
			page, err := pages.NextPage(ctx)
			if err != nil {
				yield(ObjectInfo{}, c.wrap("list", prefix, err))
				return
			}
			for _, o := range page.Contents {
				info := ObjectInfo{
					Key:          aws.ToString(o.Key),
					Size:         aws.ToInt64(o.Size),
					ETag:         aws.ToString(o.ETag),
					LastModified: aws.ToTime(o.LastModified),
				}
				if !yield(info, nil) {
					return
				}
			}
		}
	}
}

// PresignGet returns a URL with which anyone can download key, for
// presign_expiry. It does not check that the object exists.
func (c *Client) PresignGet(ctx context.Context, key string) (string, error) {
	req, err := c.presign.PresignGetObject(ctx, &awss3.GetObjectInput{Bucket: &c.cfg.Bucket, Key: &key},
		awss3.WithPresignExpires(c.cfg.PresignExpiry))
	if err != nil {
		return "", c.wrap("presign download", key, err)
	}
	return req.URL, nil
}

// PresignPut returns a URL with which anyone can upload key with one PUT, for
// presign_expiry. The request must have the header Content-Type: contentType, or
// S3 refuses it. The size is not limited: check it with Info afterwards.
func (c *Client) PresignPut(ctx context.Context, key, contentType string) (string, error) {
	if contentType == "" {
		return "", fmt.Errorf("s3: presign upload %s/%s: no content type", c.cfg.Bucket, key)
	}
	req, err := c.presign.PresignPutObject(ctx,
		&awss3.PutObjectInput{Bucket: &c.cfg.Bucket, Key: &key, ContentType: &contentType},
		awss3.WithPresignExpires(c.cfg.PresignExpiry))
	if err != nil {
		return "", c.wrap("presign upload", key, err)
	}
	return req.URL, nil
}

// wrap adds the operation and the object to err, and ErrObjectNotFound.
func (c *Client) wrap(operation, key string, err error) error {
	var resp *awshttp.ResponseError
	if errors.As(err, &resp) && resp.HTTPStatusCode() == http.StatusNotFound {
		var api smithy.APIError
		if !errors.As(err, &api) || api.ErrorCode() != "NoSuchBucket" {
			err = fmt.Errorf("%w: %w", ErrObjectNotFound, err)
		}
	}
	return fmt.Errorf("s3: %s %s/%s: %w", operation, c.cfg.Bucket, key, err)
}

// contentType returns given, or the type of the extension of key.
func contentType(key, given string) string {
	if given != "" {
		return given
	}
	if t := mime.TypeByExtension(strings.ToLower(path.Ext(key))); t != "" {
		return t
	}
	return "application/octet-stream"
}
