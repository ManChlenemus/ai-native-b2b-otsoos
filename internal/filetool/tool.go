package filetool

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"otsoos/internal/agent"
)

// Store operates on paths relative to a single workspace. Its implementation
// decides where that workspace lives and enforces the final filesystem boundary.
type Store interface {
	List(context.Context, string) (string, error)
	Read(context.Context, string) (string, error)
	Write(context.Context, string, string) (string, error)
}

type Tool struct {
	store Store
	name  string
}

func New(store Store) []agent.Tool {
	return []agent.Tool{
		Tool{store: store, name: "list_files"},
		Tool{store: store, name: "read_file"},
		Tool{store: store, name: "write_file"},
	}
}

func (t Tool) Definition() agent.Definition {
	description := map[string]string{
		"list_files": "List entries in a workspace directory. Path is relative to the workspace root; use . for the root.",
		"read_file":  "Read a UTF-8 text file in the workspace.",
		"write_file": "Write UTF-8 text to a file in the workspace, replacing its previous content.",
	}[t.name]
	properties := `"path":{"type":"string","minLength":1}`
	required := `"path"`
	if t.name == "write_file" {
		properties += `,"content":{"type":"string"}`
		required += `,"content"`
	}
	return agent.Definition{Type: "function", Function: agent.FunctionDefinition{
		Name: t.name, Description: description,
		Parameters: json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{%s},"required":[%s],"additionalProperties":false}`, properties, required)),
	}}
}

func (t Tool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var request struct {
		Path    string  `json:"path"`
		Content *string `json:"content"`
	}
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return "", agent.InvalidToolArguments(err)
	}
	if t.store == nil {
		return "", fmt.Errorf("workspace store is not configured")
	}
	p, err := workspacePath(request.Path)
	if err != nil {
		return "", agent.InvalidToolArguments(err)
	}
	switch t.name {
	case "list_files":
		return t.store.List(ctx, p)
	case "read_file":
		if p == "." {
			return "", agent.InvalidToolArguments(fmt.Errorf("path must name a file"))
		}
		content, err := t.store.Read(ctx, p)
		if err != nil {
			return "", err
		}
		if local, ok := t.store.(*LocalStore); ok {
			instructions, err := NestedInstructions(ctx, local, p)
			if err != nil {
				return "", err
			}
			if instructions != "" {
				return "Applicable AGENTS.md instructions:\n" + instructions + "\n\nFile content:\n" + content, nil
			}
		}
		return content, nil
	case "write_file":
		if p == "." || request.Content == nil {
			return "", agent.InvalidToolArguments(fmt.Errorf("path and content are required"))
		}
		return t.store.Write(ctx, p, *request.Content)
	default:
		return "", fmt.Errorf("unknown file operation")
	}
}

func workspacePath(raw string) (string, error) {
	if raw == "" || strings.ContainsAny(raw, "\\\x00") || strings.HasPrefix(raw, "/") || strings.Contains(raw, ":") {
		return "", fmt.Errorf("invalid workspace path")
	}
	if slices.Contains(strings.Split(raw, "/"), "..") {
		return "", fmt.Errorf("path leaves workspace")
	}
	return path.Clean(raw), nil
}
