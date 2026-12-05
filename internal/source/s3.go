package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/restoreproof/runner/internal/config"
)

// Object is an entry returned by an ObjectStore listing.
type Object struct {
	Key          string
	Size         int64
	LastModified time.Time
}

// ObjectStore is the subset of S3 the runner needs; fakeable in tests.
type ObjectStore interface {
	List(ctx context.Context, bucket, prefix string) ([]Object, error)
	Get(ctx context.Context, bucket, key string) (io.ReadCloser, error)
}

// S3 picks the newest object under a prefix.
type S3 struct {
	Store          ObjectStore
	Bucket, Prefix string
}

// Newest returns the most recently modified object, ignoring folder markers.
// Ties are broken by the lexically greatest key.
func Newest(objs []Object) (Object, bool) {
	var best Object
	found := false
	for _, o := range objs {
		if strings.HasSuffix(o.Key, "/") {
			continue
		}
		if !found || o.LastModified.After(best.LastModified) ||
			(o.LastModified.Equal(best.LastModified) && o.Key > best.Key) {
			best, found = o, true
		}
	}
	return best, found
}

// Fetch implements Source.
func (s *S3) Fetch(ctx context.Context) (*Backup, error) {
	objs, err := s.Store.List(ctx, s.Bucket, s.Prefix)
	if err != nil {
		return nil, fmt.Errorf("listing s3://%s/%s: %w", s.Bucket, s.Prefix, err)
	}
	obj, ok := Newest(objs)
	if !ok {
		return nil, fmt.Errorf("no backup objects found under s3://%s/%s", s.Bucket, s.Prefix)
	}
	body, err := s.Store.Get(ctx, s.Bucket, obj.Key)
	if err != nil {
		return nil, fmt.Errorf("downloading s3://%s/%s: %w", s.Bucket, obj.Key, err)
	}
	defer body.Close()
	b, err := spool(body, obj.Key)
	if err != nil {
		return nil, fmt.Errorf("downloading s3://%s/%s: %w", s.Bucket, obj.Key, err)
	}
	b.URI = fmt.Sprintf("s3://%s/%s", s.Bucket, obj.Key)
	b.CreatedAt = obj.LastModified.UTC()
	return b, nil
}

type awsStore struct{ c *s3.Client }

// NewAWSStore builds an ObjectStore using the standard AWS credential chain.
// A custom endpoint (R2, B2, MinIO) switches on path-style addressing.
func NewAWSStore(ctx context.Context, c config.S3Source) (ObjectStore, error) {
	var opts []func(*awsconfig.LoadOptions) error
	if c.Region != "" {
		opts = append(opts, awsconfig.WithRegion(c.Region))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("loading AWS config: %w", err)
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		if c.Endpoint != "" {
			o.BaseEndpoint = aws.String(c.Endpoint)
			o.UsePathStyle = true
		}
	})
	return awsStore{c: client}, nil
}

func (a awsStore) List(ctx context.Context, bucket, prefix string) ([]Object, error) {
	var out []Object
	p := s3.NewListObjectsV2Paginator(a.c, &s3.ListObjectsV2Input{Bucket: &bucket, Prefix: &prefix})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, o := range page.Contents {
			out = append(out, Object{Key: aws.ToString(o.Key), Size: aws.ToInt64(o.Size), LastModified: aws.ToTime(o.LastModified)})
		}
	}
	return out, nil
}

func (a awsStore) Get(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	res, err := a.c.GetObject(ctx, &s3.GetObjectInput{Bucket: &bucket, Key: &key})
	if err != nil {
		return nil, err
	}
	if res.Body == nil {
		return nil, errors.New("empty response body")
	}
	return res.Body, nil
}
