package filetool

import (
	"context"
	"encoding/json"
	"testing"
)

type recordingStore struct {
	op, path, content string
}

func (s *recordingStore) List(_ context.Context, p string) (string, error) {
	s.op, s.path = "list", p
	return "listed", nil
}
func (s *recordingStore) Read(_ context.Context, p string) (string, error) {
	s.op, s.path = "read", p
	return "read", nil
}
func (s *recordingStore) Write(_ context.Context, p, content string) (string, error) {
	s.op, s.path, s.content = "write", p, content
	return "written", nil
}

func TestToolsDispatch(t *testing.T) {
	store := &recordingStore{}
	for _, tc := range []struct{ name, args, op, path, content string }{
		{"list_files", `{"path":"."}`, "list", ".", ""},
		{"read_file", `{"path":"notes/a.md"}`, "read", "notes/a.md", ""},
		{"write_file", `{"path":"notes/a.md","content":"hello"}`, "write", "notes/a.md", "hello"},
	} {
		for _, tool := range New(store) {
			if tool.Definition().Function.Name != tc.name {
				continue
			}
			if !json.Valid(tool.Definition().Function.Parameters) {
				t.Fatal("invalid schema")
			}
			if _, err := tool.Execute(context.Background(), []byte(tc.args)); err != nil {
				t.Fatal(err)
			}
			if store.op != tc.op || store.path != tc.path || store.content != tc.content {
				t.Fatalf("%s: got %#v", tc.name, store)
			}
		}
	}
}

func TestPathsRejectEscape(t *testing.T) {
	for _, p := range []string{"", "../a", "a/../b", "/etc/passwd", `C:\secret`, `a\b`, "a\x00b"} {
		if _, err := workspacePath(p); err == nil {
			t.Fatalf("accepted %q", p)
		}
	}
}
