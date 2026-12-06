package googlecalendar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

type eventTestTransport func(*http.Request) (*http.Response, error)

func (f eventTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func eventTestResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func TestListPersonalEventsAcrossDST(t *testing.T) {
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	var requests int
	client := &http.Client{Transport: eventTestTransport(func(req *http.Request) (*http.Response, error) {
		requests++
		query := req.URL.Query()
		if req.Method != http.MethodGet || req.URL.Scheme != "https" || req.URL.Host != "www.googleapis.com" || req.URL.Path != "/calendar/v3/calendars/primary/events" {
			t.Fatalf("unexpected request %s %s", req.Method, req.URL)
		}
		for key, want := range map[string]string{
			"timeMin":      "2026-03-07T00:00:00-05:00",
			"timeMax":      "2026-03-09T00:00:00-04:00",
			"timeZone":     "America/New_York",
			"singleEvents": "true",
			"orderBy":      "startTime",
			"fields":       "nextPageToken,items(summary,start(date,dateTime),end(date,dateTime),status)",
		} {
			if got := query.Get(key); got != want {
				t.Errorf("%s = %q, want %q", key, got, want)
			}
		}
		switch requests {
		case 1:
			if query.Has("pageToken") {
				t.Fatal("unexpected first page token")
			}
			return eventTestResponse(200, `{"nextPageToken":"fake/+token","items":[
				{"summary":"Office hours","start":{"dateTime":"2026-03-07T09:00:00-05:00"},"end":{"dateTime":"2026-03-07T10:00:00-05:00"},"status":"confirmed","description":"extra field"},
				{"summary":"Cancelled event","status":"cancelled"}
			]}`), nil
		case 2:
			if token := query.Get("pageToken"); token != "fake/+token" {
				t.Fatalf("unexpected second page token %q", token)
			}
			return eventTestResponse(200, `{"items":[{"summary":"Holiday","start":{"date":"2026-03-08"},"end":{"date":"2026-03-09"},"status":"confirmed"}]}`), nil
		default:
			t.Fatalf("unexpected page request %d", requests)
			return nil, nil
		}
	})}
	tool := NewTool(client, location)
	if name := tool.Definition().Function.Name; name != "list_personal_events" {
		t.Fatalf("unexpected function name %q", name)
	}
	got, err := tool.Execute(t.Context(), json.RawMessage(`{"start_date":"2026-03-07","end_date":"2026-03-09"}`))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"events":[{"title":"Office hours","start":"2026-03-07T09:00:00-05:00","end":"2026-03-07T10:00:00-05:00","all_day":false},{"title":"Holiday","start":"2026-03-08","end":"2026-03-09","all_day":true}]}`
	if got != want {
		t.Errorf("events = %s, want %s", got, want)
	}
}

func TestListPersonalEventsRejectsInvalidDatesBeforeRequest(t *testing.T) {
	client := &http.Client{Transport: eventTestTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("invalid arguments reached Google Calendar")
		return nil, nil
	})}
	tool := NewTool(client, time.UTC)
	for name, arguments := range map[string]string{
		"missing start": `{"end_date":"2026-12-07"}`,
		"same day":      `{"start_date":"2026-12-06","end_date":"2026-12-06"}`,
		"end first":     `{"start_date":"2026-12-07","end_date":"2026-12-06"}`,
		"invalid date":  `{"start_date":"2026-02-30","end_date":"2026-12-07"}`,
		"timestamp":     `{"start_date":"2026-12-06T00:00:00Z","end_date":"2026-12-07"}`,
		"other account": `{"start_date":"2026-12-06","end_date":"2026-12-07","calendar":"other"}`,
		"trailing JSON": `{"start_date":"2026-12-06","end_date":"2026-12-07"} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := tool.Execute(t.Context(), json.RawMessage(arguments)); err == nil {
				t.Fatal("invalid arguments succeeded")
			}
		})
	}
}

func TestListPersonalEventsReturnsAnEmptyArray(t *testing.T) {
	client := &http.Client{Transport: eventTestTransport(func(*http.Request) (*http.Response, error) {
		return eventTestResponse(200, `{}`), nil
	})}
	got, err := NewTool(client, time.UTC).Execute(t.Context(), json.RawMessage(`{"start_date":"2026-12-06","end_date":"2026-12-07"}`))
	if err != nil || got != `{"events":[]}` {
		t.Fatalf("got (%q, %v), want empty events array", got, err)
	}
}

func TestListPersonalEventsRejectsUnsafeOrInvalidResponses(t *testing.T) {
	for name, rt := range map[string]eventTestTransport{
		"HTTP error": func(*http.Request) (*http.Response, error) {
			return eventTestResponse(403, `{"error":"private-marker"}`), nil
		},
		"transport error on later page": func(req *http.Request) (*http.Response, error) {
			if req.URL.Query().Has("pageToken") {
				return nil, errors.New("private-marker")
			}
			return eventTestResponse(200, `{"nextPageToken":"private-marker"}`), nil
		},
		"repeated next page": func(*http.Request) (*http.Response, error) {
			return eventTestResponse(200, `{"nextPageToken":"private-marker"}`), nil
		},
		"malformed JSON": func(*http.Request) (*http.Response, error) {
			return eventTestResponse(200, `private-marker`), nil
		},
		"redirect": func(req *http.Request) (*http.Response, error) {
			if req.URL.Path != "/calendar/v3/calendars/primary/events" {
				t.Fatal("followed a redirect away from the primary events endpoint")
			}
			response := eventTestResponse(302, `private-marker`)
			response.Header = http.Header{"Location": {"/different-endpoint"}}
			return response, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			var requests int
			client := &http.Client{Transport: eventTestTransport(func(req *http.Request) (*http.Response, error) {
				requests++
				if requests > 2 {
					t.Fatal("pagination failed to terminate")
				}
				return rt(req)
			})}
			got, err := NewTool(client, time.UTC).Execute(t.Context(), json.RawMessage(`{"start_date":"2026-12-06","end_date":"2026-12-07"}`))
			if err == nil || got != "" || strings.Contains(err.Error(), "private-marker") {
				t.Fatalf("got (%q, %v), want sanitized error", got, err)
			}
		})
	}
}

func TestListPersonalEventsPropagatesContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := &http.Client{Transport: eventTestTransport(func(req *http.Request) (*http.Response, error) {
		cancel()
		return nil, req.Context().Err()
	})}
	_, err := NewTool(client, time.UTC).Execute(ctx, json.RawMessage(`{"start_date":"2026-12-06","end_date":"2026-12-07"}`))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context cancellation", err)
	}
}

func TestListPersonalEventsReportsExpiredCalendarAuthorization(t *testing.T) {
	for name, rt := range map[string]eventTestTransport{
		"invalid grant": func(*http.Request) (*http.Response, error) {
			return nil, fmt.Errorf("private-marker: %w", errInvalidGrant)
		},
		"expired access token": func(*http.Request) (*http.Response, error) {
			return eventTestResponse(401, `{"error":"private-marker"}`), nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			tool := NewTool(&http.Client{Transport: rt}, time.UTC)
			_, err := tool.Execute(t.Context(), json.RawMessage(`{"start_date":"2026-12-06","end_date":"2026-12-07"}`))
			if err == nil || strings.Contains(err.Error(), "private-marker") {
				t.Fatalf("got %v, want a sanitized authorization error", err)
			}
			if name == "invalid grant" && err != errInvalidGrant {
				t.Fatalf("got %v, want invalid grant error identity", err)
			}
			if name == "expired access token" && !strings.Contains(strings.ToLower(err.Error()), "restart") {
				t.Fatalf("got %v, want a restart instruction", err)
			}
		})
	}
}
