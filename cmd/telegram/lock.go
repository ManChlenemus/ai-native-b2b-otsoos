package main

import (
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite"
)

// SQLite releases this OS file lock even after a crash. All local checkouts use
// the same user configuration directory, so an old lock file is harmless.
func acquireBotLock(path string) (func(), error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("BEGIN EXCLUSIVE"); err != nil {
		db.Close()
		return nil, fmt.Errorf("не удалось запустить бота: возможно, он уже работает в другом окне. Для CLI используйте go run ./cmd/agent-shell -backend=service. Причина: %w", err)
	}
	return func() { _, _ = db.Exec("ROLLBACK"); _ = db.Close() }, nil
}
