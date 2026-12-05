// Package source fetches backups from S3-compatible storage, files or commands.
package source

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/restoreproof/runner/internal/config"
)

// Backup is a fetched backup on local disk.
type Backup struct {
	URI       string
	Path      string // local file holding the (possibly gzipped) bytes
	Size      int64  // bytes of the file as stored
	SHA256    string // hex digest of the file as stored
	CreatedAt time.Time
	Gzip      bool

	cleanup func()
}

// Open returns a reader over the logical (decompressed) backup contents.
func (b *Backup) Open() (io.ReadCloser, error) {
	f, err := os.Open(b.Path)
	if err != nil {
		return nil, err
	}
	if !b.Gzip {
		return f, nil
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("reading gzip stream: %w", err)
	}
	return &gzipReadCloser{zr: zr, f: f}, nil
}

// Close removes any temporary file.
func (b *Backup) Close() {
	if b.cleanup != nil {
		b.cleanup()
	}
}

type gzipReadCloser struct {
	zr *gzip.Reader
	f  *os.File
}

func (g *gzipReadCloser) Read(p []byte) (int, error) { return g.zr.Read(p) }
func (g *gzipReadCloser) Close() error {
	g.zr.Close()
	return g.f.Close()
}

// Source produces a Backup.
type Source interface {
	Fetch(ctx context.Context) (*Backup, error)
}

// New builds the Source described by cfg.
func New(ctx context.Context, cfg config.Source) (Source, error) {
	switch {
	case cfg.S3 != nil:
		store, err := NewAWSStore(ctx, *cfg.S3)
		if err != nil {
			return nil, err
		}
		return &S3{Store: store, Bucket: cfg.S3.Bucket, Prefix: cfg.S3.Prefix}, nil
	case cfg.File != "":
		return File{Path: cfg.File}, nil
	case cfg.Command != "":
		return Command{Cmd: cfg.Command}, nil
	}
	return nil, errors.New("no source configured")
}

// IsGzip reports whether a backup named name whose first bytes are head is gzipped.
func IsGzip(name string, head []byte) bool {
	return strings.HasSuffix(strings.ToLower(name), ".gz") || bytes.HasPrefix(head, []byte{0x1f, 0x8b})
}

// spool streams r into a temp file, hashing as it goes.
func spool(r io.Reader, name string) (*Backup, error) {
	f, err := os.CreateTemp("", "restoreproof-*.bak")
	if err != nil {
		return nil, fmt.Errorf("creating temp file: %w", err)
	}
	b := &Backup{Path: f.Name(), cleanup: func() { os.Remove(f.Name()) }}
	fail := func(err error) (*Backup, error) {
		f.Close()
		b.Close()
		return nil, err
	}
	br := bufio.NewReaderSize(r, 64<<10)
	head, _ := br.Peek(2)
	b.Gzip = IsGzip(name, head)

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), br)
	if err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return fail(err)
	}
	b.Size, b.SHA256 = n, hex.EncodeToString(h.Sum(nil))
	return b, nil
}
