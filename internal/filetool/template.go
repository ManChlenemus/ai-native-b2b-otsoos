package filetool

import (
	"embed"
	"errors"
	"io/fs"
)

//go:embed templates/AGENTS.md templates/skills/file-workflow/SKILL.md
var templates embed.FS

func InstallTemplates(store *LocalStore) error {
	for _, name := range []string{"AGENTS.md", "skills/file-workflow/SKILL.md"} {
		if _, err := store.root.Stat(name); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		data, err := templates.ReadFile("templates/" + name)
		if err != nil {
			return err
		}
		if name != "AGENTS.md" {
			if err := store.root.MkdirAll("skills/file-workflow", 0700); err != nil {
				return err
			}
		}
		if err := store.root.WriteFile(name, data, 0644); err != nil {
			return err
		}
	}
	return nil
}
