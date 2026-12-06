package reminder

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestRestartDeliveryAndNoDuplicate(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "reminders.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	due := time.Now().Add(time.Hour)
	r, err := s.Create(ctx, 42, "проверка", due, "Europe/Moscow", "once")
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	calls := 0
	send := func(_ context.Context, id int64, text string) (int64, error) {
		calls++
		if id != 42 || text != "⏰ Напоминание: проверка" {
			t.Fatal(id, text)
		}
		return 123, nil
	}
	if err = s.Tick(ctx, due.Add(-time.Second), send); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("sent early")
	}
	for range 2 {
		if err = s.Tick(ctx, due.Add(time.Second), send); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
	var message int64
	if err = s.db.QueryRow("SELECT message_id FROM deliveries WHERE reminder_id=?", r.ID).Scan(&message); err != nil || message != 123 {
		t.Fatal(message, err)
	}
	items, _ := s.List(ctx, 42)
	if len(items) != 1 || items[0].Status != "sent" {
		t.Fatal(items)
	}
}

func TestRetryCancellationAndOwners(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	due := time.Now().Add(time.Hour)
	r, err := s.Create(ctx, 42, "retry", due, "UTC", "once")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Cancel(ctx, 99, r.ID); err == nil {
		t.Fatal("another user cancelled reminder")
	}
	others, _ := s.List(ctx, 99)
	if len(others) != 0 {
		t.Fatal("owner isolation")
	}
	if err = s.Tick(ctx, due, func(context.Context, int64, string) (int64, error) { return 0, errors.New("offline") }); err == nil {
		t.Fatal("expected failure")
	}
	if err = s.Cancel(ctx, 42, r.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.Tick(ctx, due.Add(time.Minute), func(context.Context, int64, string) (int64, error) { t.Fatal("cancelled reminder sent"); return 0, nil }); err != nil {
		t.Fatal(err)
	}
}

func TestFailedDeliveryRetriesAfterRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "r.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	due := time.Now().Add(time.Hour)
	if _, err = s.Create(ctx, 42, "retry", due, "UTC", "once"); err != nil {
		t.Fatal(err)
	}
	_ = s.Tick(ctx, due, func(context.Context, int64, string) (int64, error) { return 0, errors.New("offline") })
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	calls := 0
	if err = s.Tick(ctx, due.Add(time.Minute), func(context.Context, int64, string) (int64, error) { calls++; return 456, nil }); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestDailyKeepsLocalTimeAcrossDST(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	due := time.Date(time.Now().Year()+1, time.March, 27, 9, 0, 0, 0, loc)
	// Find the next clock change instead of depending on today's date.
	for {
		_, a := due.Zone()
		_, b := due.AddDate(0, 0, 1).Zone()
		if a != b {
			break
		}
		due = due.AddDate(0, 0, 1)
	}
	if _, err = s.Create(ctx, 42, "daily", due, "Europe/Berlin", "daily"); err != nil {
		t.Fatal(err)
	}
	if err = s.Tick(ctx, due, func(context.Context, int64, string) (int64, error) { return 1, nil }); err != nil {
		t.Fatal(err)
	}
	items, err := s.List(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	next, err := time.Parse(time.RFC3339, items[0].At)
	if err != nil {
		t.Fatal(err)
	}
	if next.In(loc).Hour() != 9 || !next.Equal(due.AddDate(0, 0, 1)) {
		t.Fatal(next)
	}
}

func TestToolValidation(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tool := Tools(s, 42)[0]
	for _, args := range []string{`{"text":"test","after_seconds":-1,"timezone":"UTC"}`, `{"text":"test","after_seconds":1,"timezone":"bad"}`, `{"text":"test","at":"tomorrow","timezone":"UTC"}`} {
		if _, err := tool.Execute(context.Background(), []byte(args)); err == nil {
			t.Fatal(args)
		}
	}
	if _, err = tool.Execute(context.Background(), []byte(`{"text":"test","after_seconds":60,"timezone":"Europe/Moscow"}`)); err != nil {
		t.Fatal(err)
	}
	items, _ := s.List(context.Background(), 42)
	if len(items) != 1 {
		t.Fatal(items)
	}
}
