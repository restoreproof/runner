package source

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsGzip(t *testing.T) {
	tests := []struct {
		name string
		head []byte
		want bool
	}{
		{"a.dump.gz", nil, true},
		{"A.SQL.GZ", nil, true},
		{"a.dump", []byte{0x1f, 0x8b}, true},
		{"a.dump", []byte("PG"), false},
		{"", nil, false},
	}
	for _, tc := range tests {
		if got := IsGzip(tc.name, tc.head); got != tc.want {
			t.Errorf("IsGzip(%q,%v)=%v want %v", tc.name, tc.head, got, tc.want)
		}
	}
}

func TestNewest(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	objs := []Object{
		{Key: "pg/", LastModified: t0.Add(100 * time.Hour)},
		{Key: "pg/a.dump", LastModified: t0},
		{Key: "pg/c.dump", LastModified: t0.Add(time.Hour)},
		{Key: "pg/b.dump", LastModified: t0.Add(time.Hour)},
	}
	got, ok := Newest(objs)
	if !ok || got.Key != "pg/c.dump" {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
	if _, ok := Newest([]Object{{Key: "dir/"}}); ok {
		t.Fatal("folder markers must be ignored")
	}
	if _, ok := Newest(nil); ok {
		t.Fatal("empty list has no newest")
	}
}

type fakeStore struct {
	objs []Object
	data map[string][]byte
	got  string
}

func (f *fakeStore) List(context.Context, string, string) ([]Object, error) { return f.objs, nil }
func (f *fakeStore) Get(_ context.Context, _, key string) (io.ReadCloser, error) {
	f.got = key
	return io.NopCloser(bytes.NewReader(f.data[key])), nil
}

func gz(t *testing.T, s string) []byte {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	w.Write([]byte(s))
	w.Close()
	return buf.Bytes()
}

func TestS3FetchPicksNewestAndDecompresses(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	payload := gz(t, "SELECT 1;")
	fs := &fakeStore{
		objs: []Object{{Key: "p/old.sql.gz", LastModified: t0.Add(-24 * time.Hour)}, {Key: "p/new.sql.gz", LastModified: t0}},
		data: map[string][]byte{"p/new.sql.gz": payload, "p/old.sql.gz": []byte("old")},
	}
	b, err := (&S3{Store: fs, Bucket: "bk", Prefix: "p/"}).Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if fs.got != "p/new.sql.gz" || b.URI != "s3://bk/p/new.sql.gz" || !b.CreatedAt.Equal(t0) {
		t.Errorf("unexpected backup %+v (got key %s)", b, fs.got)
	}
	sum := sha256.Sum256(payload)
	if b.SHA256 != hex.EncodeToString(sum[:]) || b.Size != int64(len(payload)) {
		t.Errorf("sha/size wrong: %s %d", b.SHA256, b.Size)
	}
	r, err := b.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if txt, _ := io.ReadAll(r); string(txt) != "SELECT 1;" {
		t.Errorf("decompressed %q", txt)
	}
	path := b.Path
	b.Close()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("temp file not removed")
	}
}

func TestS3FetchEmpty(t *testing.T) {
	_, err := (&S3{Store: &fakeStore{}, Bucket: "b", Prefix: "p/"}).Fetch(context.Background())
	if err == nil || !strings.Contains(err.Error(), "no backup objects") {
		t.Fatalf("got %v", err)
	}
}

func TestFileFetch(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.dump")
	os.WriteFile(p, []byte("PGDMP"), 0o600)
	b, err := File{Path: p}.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if b.Size != 5 || b.Gzip || len(b.SHA256) != 64 || !strings.HasPrefix(b.URI, "file://") {
		t.Errorf("%+v", b)
	}
	b.Close() // must not delete the user's file
	if _, err := os.Stat(p); err != nil {
		t.Error("source file removed")
	}
	if _, err := (File{Path: p + ".missing"}).Fetch(context.Background()); err == nil {
		t.Error("expected error")
	}
}

func TestCommandFetch(t *testing.T) {
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	b, err := Command{Cmd: "printf hello", Now: func() time.Time { return now }}.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Size != 5 || !b.CreatedAt.Equal(now) {
		t.Errorf("%+v", b)
	}
	if _, err := (Command{Cmd: "echo boom >&2; exit 3"}).Fetch(context.Background()); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("expected failure with stderr, got %v", err)
	}
}

func TestCommandFetchCancelDoesNotHang(t *testing.T) {
	old := commandWaitDelay
	commandWaitDelay = 200 * time.Millisecond
	defer func() { commandWaitDelay = old }()
	// A grandchild keeps stdout open after the shell is killed.
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Command{Cmd: "printf PGDMP; sleep 30 & wait"}.Fetch(ctx)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("expected an error after cancellation")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Fetch did not return after cancellation")
	}
}
