package filetool

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

const maxReadBytes = 64 << 10
const maxEntries = 200

type LocalStore struct{ root *os.Root }

func OpenLocal(dir string) (*LocalStore, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &LocalStore{root}, nil
}

func (s *LocalStore) Close() error { return s.root.Close() }

func (s *LocalStore) List(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	dir, err := s.root.Open(path)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(maxEntries + 1)
	if err != nil && err != io.EOF {
		return "", err
	}
	if len(entries) > maxEntries {
		return "", fmt.Errorf("directory has more than %d entries", maxEntries)
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	return strings.Join(names, "\n"), nil
}

func (s *LocalStore) Read(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f, err := s.root.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxReadBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxReadBytes || !utf8.Valid(data) {
		return "", fmt.Errorf("file exceeds %d bytes or is not UTF-8", maxReadBytes)
	}
	return string(data), nil
}

func (s *LocalStore) Write(ctx context.Context, path, content string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(content) > maxReadBytes || !utf8.ValidString(content) {
		return "", fmt.Errorf("content exceeds %d bytes or is not UTF-8", maxReadBytes)
	}
	if err := s.root.WriteFile(path, []byte(content), 0666); err != nil {
		return "", err
	}
	return "written", nil
}
