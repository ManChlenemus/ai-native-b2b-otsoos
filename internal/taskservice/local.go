package taskservice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"otsoos/internal/agent"
	"otsoos/internal/filetool"
	"otsoos/internal/gateway"
	"otsoos/internal/shelltool"
	"otsoos/sandbox"
)

func OpenLocal(token string, model *gateway.Client) (*Service, error) {
	return openLocal(token, model, "")
}

func OpenLocalFor(token string, model *gateway.Client, userID int64, legacyOwner bool) (*Service, error) {
	if legacyOwner {
		return openLocal(token, model, "")
	}
	return openLocal(token, model, filepath.Join("users", strconv.FormatInt(userID, 10)))
}

func openLocal(token string, model *gateway.Client, ownerPath string) (*Service, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	ownerDir := filepath.Join(base, "otsoos", "task-service", ownerPath)
	path := filepath.Join(ownerDir, "state.json")
	return NewWithRecorder(path, token, func(ctx context.Context, history []agent.Message) (string, error) {
		id, ok := ctx.Value(taskIDKey{}).(string)
		if !ok || id == "" {
			return "", errors.New("missing task ID")
		}
		workspace := filepath.Join(ownerDir, "workspaces", id)
		if err := os.MkdirAll(workspace, 0700); err != nil {
			return "", err
		}
		if err := os.Chmod(workspace, 0777); err != nil {
			return "", err
		}
		files, err := filetool.OpenLocal(workspace)
		if err != nil {
			return "", err
		}
		defer files.Close()
		if err := filetool.InstallTemplates(files); err != nil {
			return "", err
		}
		cfg := sandbox.DefaultConfig()
		cfg.WorkspaceDir = workspace
		shell, err := shelltool.New(cfg)
		if err != nil {
			return "", err
		}
		defer shell.Close(context.Background())
		history = append([]agent.Message(nil), history...)
		if instructions, err := filetool.Instructions(ctx, files, "."); err != nil {
			return "", err
		} else {
			history[0].Content += "\nWorkspace instructions:\n" + instructions
		}
		if skill, err := files.Read(ctx, "skills/file-workflow/SKILL.md"); err == nil {
			history[0].Content += "\nFile workflow skill:\n" + skill
		} else {
			return "", err
		}
		runner := agent.Agent{Model: model, Recorder: model.Recorder, Tools: append(append([]agent.Tool{shell}, filetool.New(files)...), filetool.SkillTool{Store: files})}
		result, err := runner.Run(ctx, history)
		if err != nil {
			return "", err
		}
		return result[len(result)-1].Content, nil
	}, model.Recorder)
}
