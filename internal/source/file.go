package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// File reads a backup from a local path without copying it.
type File struct{ Path string }

// Fetch implements Source.
func (s File) Fetch(context.Context) (*Backup, error) {
	f, err := os.Open(s.Path)
	if err != nil {
		return nil, fmt.Errorf("opening backup file: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, fmt.Errorf("backup file %s is a directory", s.Path)
	}
	head := make([]byte, 2)
	n, _ := io.ReadFull(f, head)
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, fmt.Errorf("hashing backup file: %w", err)
	}
	abs, err := filepath.Abs(s.Path)
	if err != nil {
		abs = s.Path
	}
	return &Backup{
		URI:       "file://" + filepath.ToSlash(abs),
		Path:      s.Path,
		Size:      st.Size(),
		SHA256:    hex.EncodeToString(h.Sum(nil)),
		CreatedAt: st.ModTime().UTC(),
		Gzip:      IsGzip(s.Path, head[:n]),
	}, nil
}
