package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"otsoos/internal/agent"
)

type sessionStore struct {
	lock    *os.File
	path    string
	history []agent.Message
}

func openSession(id string) (*sessionStore, []agent.Message, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, nil, err
	}
	dir := filepath.Join(base, "otsoos", "agent-shell", "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, nil, err
	}
	path := filepath.Join(dir, fmt.Sprintf("%x", sha256.Sum256([]byte(id))))
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, nil, err
	}
	if err := lockSession(lock); err != nil {
		lock.Close()
		return nil, nil, fmt.Errorf("cannot lock session %q: %w", id, err)
	}
	s := &sessionStore{lock: lock, path: path + ".json"}
	if err := writeSnapshot(path+".name", id); err != nil {
		lock.Close()
		return nil, nil, err
	}
	data, err := os.ReadFile(s.path)
	if err == nil {
		err = json.Unmarshal(data, &s.history)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		lock.Close()
		return nil, nil, fmt.Errorf("load session: %w", err)
	}
	return s, s.history, nil
}

func (s *sessionStore) record(msg agent.Message) error {
	history := append(s.history, msg)
	if err := writeSnapshot(s.path, history); err != nil {
		return err
	}
	s.history = history
	return nil
}

func writeSnapshot(path string, value any) error {
	f, err := os.CreateTemp(filepath.Dir(path), "history-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(value)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return nil
}

type summarySnapshot struct {
	Covered int
	Notes   string
}

func (s *sessionStore) restoreWindow(w *contextWindow) error {
	path := s.path + ".summary"
	var snapshot summarySnapshot
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// A summary is a rebuildable cache. The journal remains authoritative.
	if json.Unmarshal(data, &snapshot) == nil && snapshot.Covered > 1 && snapshot.Covered <= len(s.history) && s.history[snapshot.Covered-1].Role == "user" && validNotes(snapshot.Notes, min(768, w.budget/4)) {
		w.covered, w.summary = snapshot.Covered, snapshot.Notes
	}
	w.save = func() error { return writeSnapshot(path, summarySnapshot{w.covered, w.summary}) }
	return nil
}

// Keep the mount separate from conversation logs and shared user memory.
func chatWorkspace(id string) (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	root := filepath.Join(base, "otsoos", "agent-shell", "workspaces")
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(root, fmt.Sprintf("%x", sha256.Sum256([]byte(id))))
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	// The private parent controls host access. The sandbox runs as UID 10001.
	if err := os.Chmod(path, 0777); err != nil {
		return "", err
	}
	return path, nil
}
