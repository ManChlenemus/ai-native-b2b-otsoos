package filetool

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalStore(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	store, err := OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	if _, err := store.Write(ctx, "sub/a.txt", "hello"); err != nil {
		t.Fatal(err)
	}
	got, err := store.Read(ctx, "sub/a.txt")
	if err != nil || got != "hello" {
		t.Fatalf("read: %q %v", got, err)
	}
	got, err = store.List(ctx, "sub")
	if err != nil || got != "a.txt" {
		t.Fatalf("list: %q %v", got, err)
	}
	if _, err := store.Read(ctx, "../outside"); err == nil {
		t.Fatal("escaped root")
	}
	if _, err := store.Write(ctx, "sub/b.txt", strings.Repeat("x", maxReadBytes+1)); err == nil {
		t.Fatal("accepted oversized write")
	}
}

func TestTemplatesAndNestedInstructions(t *testing.T) {
	ctx := context.Background()
	store, err := OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := InstallTemplates(store); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(ctx, "skills/file-workflow/SKILL.md"); err != nil {
		t.Fatal(err)
	}
	if err := store.root.Mkdir("sub", 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Write(ctx, "sub/AGENTS.md", "Nested rule"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Write(ctx, "sub/a.txt", "content"); err != nil {
		t.Fatal(err)
	}
	got, err := New(store)[1].Execute(ctx, []byte(`{"path":"sub/a.txt"}`))
	if err != nil || !strings.Contains(got, "Nested rule") || !strings.Contains(got, "content") || !strings.Contains(got, "AGENTS.md") {
		t.Fatalf("instructions: %q %v", got, err)
	}
	root, err := Instructions(ctx, store, "root.txt")
	if err != nil || strings.Count(root, "AGENTS.md:") != 1 {
		t.Fatalf("root instructions duplicated: %q %v", root, err)
	}
	plain, err := New(store)[1].Execute(ctx, []byte(`{"path":"AGENTS.md"}`))
	if err != nil || strings.Contains(plain, "Applicable AGENTS.md instructions:") {
		t.Fatalf("root repeated in read result: %q %v", plain, err)
	}
}
