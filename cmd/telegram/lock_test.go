package main

import (
	"path/filepath"
	"testing"
)

func TestOnlyOneLocalBot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bot-lock.db")
	release, err := acquireBotLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	second, err := acquireBotLock(path)
	if err == nil {
		second()
		t.Fatal("second bot acquired the same lock")
	}
	release()
	third, err := acquireBotLock(path)
	if err != nil {
		t.Fatalf("restart failed: %v", err)
	}
	third()
}
