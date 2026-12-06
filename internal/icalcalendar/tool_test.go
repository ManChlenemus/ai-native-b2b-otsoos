package icalcalendar

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type testTransport func(*http.Request) (*http.Response, error)

func (transport testTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestToolReadsFreshEvents(t *testing.T) {
	const feed = "https://calendar.yandex.ru/export/ics.xml?private_token=test-secret"
	tool, err := NewTool(feed, time.FixedZone("Europe/Moscow", 3*60*60))
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	tool.client.Transport = testTransport(func(request *http.Request) (*http.Response, error) {
		if request.Method != http.MethodGet || request.URL.String() != feed || request.Header.Get("Cache-Control") != "no-cache" {
			t.Fatalf("unexpected calendar request: %v", request)
		}
		calls++
		body := fmt.Sprintf("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//OTSOOS//Test//EN\r\nBEGIN:VEVENT\r\nUID:demo\r\nDTSTAMP:20261206T100000Z\r\nDTSTART:20261207T%02d0000Z\r\nDTEND:20261207T%02d0000Z\r\nSUMMARY:Тест встречи\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n", 9+calls, 10+calls)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for _, want := range []string{"2026-12-07T13:00:00+03:00", "2026-12-07T14:00:00+03:00"} {
		data, err := tool.Execute(t.Context(), []byte(`{"start_date":"2026-12-07","end_date":"2026-12-08"}`))
		if err != nil || !strings.Contains(data, want) || !strings.Contains(data, "Тест встречи") {
			t.Fatalf("got %q, %v, want a meeting starting %s", data, err, want)
		}
	}
	if calls != 2 || tool.Definition().Function.Name != "list_personal_events" {
		t.Fatalf("unexpected requests or tool name: %d, %s", calls, tool.Definition().Function.Name)
	}
}

func TestToolKeepsFeedURLOutOfErrors(t *testing.T) {
	const marker = "test-secret"
	tool, err := NewTool("https://calendar.yandex.ru/export/ics.xml?private_token="+marker, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	tool.client.Transport = testTransport(func(request *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("cannot reach %s", request.URL)
	})
	args := []byte(`{"start_date":"2026-12-07","end_date":"2026-12-08"}`)
	if _, err = tool.Execute(t.Context(), args); err == nil || strings.Contains(err.Error(), marker) {
		t.Fatalf("expected sanitized request error, got %v", err)
	}
	if _, err = NewTool("http://calendar.yandex.ru/export/ics.xml?private_token="+marker, time.UTC); err == nil || strings.Contains(err.Error(), marker) {
		t.Fatalf("expected sanitized HTTPS validation error, got %v", err)
	}
}

func TestToolDoesNotFollowFeedRedirects(t *testing.T) {
	const feed = "https://calendar.yandex.ru/export/ics.xml?private_token=test-secret"
	tool, err := NewTool(feed, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	tool.client.Transport = testTransport(func(request *http.Request) (*http.Response, error) {
		if request.URL.String() != feed {
			t.Fatalf("followed a redirect to %s", request.URL.Host)
		}
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": {"https://example.invalid/calendar?secret=test-secret"}},
			Body:       io.NopCloser(strings.NewReader("test-secret")),
		}, nil
	})
	args := []byte(`{"start_date":"2026-12-07","end_date":"2026-12-08"}`)
	if _, err := tool.Execute(t.Context(), args); err == nil || strings.Contains(err.Error(), "test-secret") {
		t.Fatalf("expected sanitized redirect error, got %v", err)
	}
}
