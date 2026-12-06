package filetool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"otsoos/internal/agent"
)

// Instructions reads workspace instructions through the same confined store as file tools.
func Instructions(ctx context.Context, store *LocalStore, target string) (string, error) {
	return instructions(ctx, store, target, true)
}

func NestedInstructions(ctx context.Context, store *LocalStore, target string) (string, error) {
	return instructions(ctx, store, target, false)
}

func instructions(ctx context.Context, store *LocalStore, target string, includeRoot bool) (string, error) {
	p, err := workspacePath(target)
	if err != nil {
		return "", err
	}
	var result []string
	dir := "."
	parts := []string{}
	if p != "." && path.Dir(p) != "." {
		parts = strings.Split(path.Dir(p), "/")
	}
	for _, part := range append([]string{""}, parts...) {
		if part != "" && part != "." {
			dir = path.Join(dir, part)
		}
		name := path.Join(dir, "AGENTS.md")
		if dir == "." && !includeRoot {
			continue
		}
		content, err := store.Read(ctx, name)
		if err != nil {
			if _, statErr := store.root.Stat(name); statErr != nil && (isMissing(statErr)) {
				continue
			}
			return "", err
		}
		result = append(result, name+":\n"+content)
	}
	return strings.Join(result, "\n\n"), nil
}

func isMissing(err error) bool { return errors.Is(err, fs.ErrNotExist) }

type SkillTool struct{ Store *LocalStore }

func (SkillTool) Definition() agent.Definition {
	return agent.Definition{Type: "function", Function: agent.FunctionDefinition{Name: "load_skill", Description: "Load a workspace skill's full SKILL.md instructions by name", Parameters: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"],"additionalProperties":false}`)}}
}

func (t SkillTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var request struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(args, &request); err != nil {
		return "", agent.InvalidToolArguments(err)
	}
	if request.Name == "" || strings.ContainsAny(request.Name, "/\\.") {
		return "", agent.InvalidToolArguments(fmt.Errorf("invalid skill name"))
	}
	return t.Store.Read(ctx, path.Join("skills", request.Name, "SKILL.md"))
}

func SkillCatalog(ctx context.Context, store *LocalStore) string {
	entries, err := store.root.Open("skills")
	if err != nil {
		return ""
	}
	defer entries.Close()
	list, err := entries.ReadDir(100)
	if err != nil {
		return ""
	}
	var out []string
	for _, entry := range list {
		if !entry.IsDir() {
			continue
		}
		content, err := store.Read(ctx, path.Join("skills", entry.Name(), "SKILL.md"))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(content, "\n") {
			if strings.HasPrefix(line, "description:") {
				out = append(out, entry.Name()+": "+strings.TrimSpace(strings.TrimPrefix(line, "description:")))
				break
			}
		}
	}
	return strings.Join(out, "\n")
}
