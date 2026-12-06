package reminder

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	_ "modernc.org/sqlite"
	"os"
	"path/filepath"
	"time"
	_ "time/tzdata"
)

type Store struct{ db *sql.DB }

const (
	maxTextBytes       = 3000
	pollInterval       = time.Second
	retryDelay         = time.Minute
	deliveryLease      = 2 * time.Minute
	deliveryTimeout    = 30 * time.Second
	persistenceTimeout = 5 * time.Second
)

type Reminder struct {
	ID     string `json:"id"`
	Owner  int64  `json:"-"`
	Text   string `json:"text"`
	At     string `json:"at"`
	Zone   string `json:"timezone"`
	Repeat string `json:"repeat"`
	Status string `json:"status"`
}
type Sender func(context.Context, int64, string) (int64, error)

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA busy_timeout=5000;
 CREATE TABLE IF NOT EXISTS reminders (
 id TEXT PRIMARY KEY, owner INTEGER NOT NULL, text TEXT NOT NULL, at INTEGER NOT NULL,
 zone TEXT NOT NULL, repeat TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active');
 CREATE TABLE IF NOT EXISTS deliveries (
 reminder_id TEXT NOT NULL, due INTEGER NOT NULL, status TEXT NOT NULL DEFAULT 'pending',
 next_attempt INTEGER NOT NULL DEFAULT 0, message_id INTEGER, attempts INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(reminder_id,due));`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Create(ctx context.Context, owner int64, text string, at time.Time, zone, repeat string) (Reminder, error) {
	var empty Reminder
	if owner <= 0 || len(text) == 0 || len(text) > maxTextBytes {
		return empty, errors.New("text must contain 1..3000 bytes and owner must be valid")
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return empty, fmt.Errorf("invalid timezone: %w", err)
	}
	if repeat == "" {
		repeat = "once"
	}
	if repeat != "once" && repeat != "daily" && repeat != "weekly" {
		return empty, errors.New("repeat must be once, daily or weekly")
	}
	if !at.After(time.Now()) {
		return empty, errors.New("reminder time must be in the future")
	}
	var key [16]byte
	if _, err = rand.Read(key[:]); err != nil {
		return empty, err
	}
	id := hex.EncodeToString(key[:])
	_, err = s.db.ExecContext(ctx, `INSERT INTO reminders(id,owner,text,at,zone,repeat) VALUES(?,?,?,?,?,?)`, id, owner, text, at.UTC().UnixMilli(), zone, repeat)
	return Reminder{id, owner, text, at.In(loc).Format(time.RFC3339), zone, repeat, "active"}, err
}
func (s *Store) List(ctx context.Context, owner int64) ([]Reminder, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,text,at,zone,repeat,status FROM reminders WHERE owner=? ORDER BY at DESC LIMIT 100`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Reminder{}
	for rows.Next() {
		var r Reminder
		var at int64
		r.Owner = owner
		if err = rows.Scan(&r.ID, &r.Text, &at, &r.Zone, &r.Repeat, &r.Status); err != nil {
			return nil, err
		}
		loc, _ := time.LoadLocation(r.Zone)
		if loc == nil {
			loc = time.UTC
		}
		r.At = time.UnixMilli(at).In(loc).Format(time.RFC3339)
		items = append(items, r)
	}
	return items, rows.Err()
}
func (s *Store) Cancel(ctx context.Context, owner int64, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE reminders SET status='cancelled' WHERE id=? AND owner=?`, id, owner)
	if err != nil {
		return err
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return errors.New("reminder not found")
	}
	_, err = tx.ExecContext(ctx, `UPDATE deliveries SET status='cancelled' WHERE reminder_id=? AND status='pending'`, id)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Tick claims one occurrence durably before sending. A lease permits recovery after a crash.
// Telegram has no idempotency key: a crash after send but before acknowledgement may duplicate delivery.
func (s *Store) Tick(ctx context.Context, now time.Time, send Sender) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id, text, zone, repeat string
	var owner, at int64
	err = tx.QueryRowContext(ctx, `SELECT id,owner,text,at,zone,repeat FROM reminders WHERE status='active' AND at<=? ORDER BY at LIMIT 1`, now.UnixMilli()).Scan(&id, &owner, &text, &at, &zone, &repeat)
	if err == nil {
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO deliveries(reminder_id,due) VALUES(?,?)`, id, at); err != nil {
			return err
		}
		if repeat == "once" {
			_, err = tx.ExecContext(ctx, `UPDATE reminders SET status='queued' WHERE id=?`, id)
		} else {
			loc, e := time.LoadLocation(zone)
			if e != nil {
				return e
			}
			next := time.UnixMilli(at).In(loc)
			days := 1
			if repeat == "weekly" {
				days = 7
			}
			for !next.After(now) {
				next = next.AddDate(0, 0, days)
			}
			_, err = tx.ExecContext(ctx, `UPDATE reminders SET at=? WHERE id=?`, next.UTC().UnixMilli(), id)
		}
		if err != nil {
			return err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	err = tx.QueryRowContext(ctx, `SELECT d.reminder_id,r.owner,r.text,d.due FROM deliveries d JOIN reminders r ON r.id=d.reminder_id WHERE r.status!='cancelled' AND d.status IN ('pending','sending') AND d.next_attempt<=? ORDER BY d.due LIMIT 1`, now.UnixMilli()).Scan(&id, &owner, &text, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return tx.Commit()
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE deliveries SET status='sending',next_attempt=?,attempts=attempts+1 WHERE reminder_id=? AND due=?`, now.Add(deliveryLease).UnixMilli(), id, at)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	deliveryCtx, cancel := context.WithTimeout(ctx, deliveryTimeout)
	defer cancel()
	messageID, sendErr := send(deliveryCtx, owner, "⏰ Напоминание: "+text)
	// Persist the outcome even if shutdown cancelled the delivery context.
	saveCtx, stop := context.WithTimeout(context.Background(), persistenceTimeout)
	defer stop()
	if sendErr != nil {
		_, err = s.db.ExecContext(saveCtx, `UPDATE deliveries SET status='pending',next_attempt=? WHERE reminder_id=? AND due=?`, now.Add(retryDelay).UnixMilli(), id, at)
		return errors.Join(sendErr, err)
	}
	tx, err = s.db.BeginTx(saveCtx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(saveCtx, `UPDATE deliveries SET status='sent',message_id=? WHERE reminder_id=? AND due=?`, messageID, id, at); err != nil {
		return err
	}
	if _, err = tx.ExecContext(saveCtx, `UPDATE reminders SET status='sent' WHERE id=? AND status='queued'`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Run(ctx context.Context, send Sender, report func(error)) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		if err := s.Tick(ctx, time.Now(), send); err != nil && ctx.Err() == nil && report != nil {
			report(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
