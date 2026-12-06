package googlecalendar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"otsoos/internal/agent"
)

const primaryEventsURL = "https://www.googleapis.com/calendar/v3/calendars/primary/events"

// Tool lists events in the authenticated account's primary calendar.
type Tool struct {
	client   *http.Client
	location *time.Location
}

// NewTool uses an OAuth-authenticated client and interprets dates in location.
func NewTool(client *http.Client, location *time.Location) *Tool {
	if client != nil {
		calendarClient := *client
		calendarClient.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		client = &calendarClient
	}
	if location == nil {
		location = time.UTC
	}
	return &Tool{client: client, location: location}
}

func (t *Tool) Definition() agent.Definition {
	return agent.Definition{Type: "function", Function: agent.FunctionDefinition{
		Name:        "list_personal_events",
		Description: "Read events overlapping a local date range on your primary Google Calendar. All-day event end dates are exclusive.",
		Parameters: json.RawMessage(`{
			"type":"object",
			"properties":{
				"start_date":{"type":"string","format":"date","description":"Inclusive local date in YYYY-MM-DD format"},
				"end_date":{"type":"string","format":"date","description":"Exclusive local date in YYYY-MM-DD format"}
			},
			"required":["start_date","end_date"],
			"additionalProperties":false
		}`),
	}}
}

type calendarEventTime struct {
	Date     string `json:"date"`
	DateTime string `json:"dateTime"`
}

type calendarEventsPage struct {
	NextPageToken string `json:"nextPageToken"`
	Items         []struct {
		Summary string            `json:"summary"`
		Start   calendarEventTime `json:"start"`
		End     calendarEventTime `json:"end"`
		Status  string            `json:"status"`
	} `json:"items"`
}

type personalEvent struct {
	Title  string `json:"title"`
	Start  string `json:"start"`
	End    string `json:"end"`
	AllDay bool   `json:"all_day"`
}

func (t *Tool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var request struct {
		StartDate string `json:"start_date"`
		EndDate   string `json:"end_date"`
	}
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.DisallowUnknownFields()
	if !json.Valid(args) || decoder.Decode(&request) != nil {
		return "", errors.New("provide start_date and end_date as local dates in YYYY-MM-DD format")
	}
	start, err := time.ParseInLocation(time.DateOnly, request.StartDate, t.location)
	if err != nil || start.Format(time.DateOnly) != request.StartDate {
		return "", errors.New("start_date must be a valid local date in YYYY-MM-DD format")
	}
	end, err := time.ParseInLocation(time.DateOnly, request.EndDate, t.location)
	if err != nil || end.Format(time.DateOnly) != request.EndDate {
		return "", errors.New("end_date must be a valid local date in YYYY-MM-DD format")
	}
	if !end.After(start) {
		return "", errors.New("end_date must be after start_date")
	}
	if t.client == nil {
		return "", errors.New("Google Calendar client is unavailable")
	}

	query := url.Values{
		"timeMin":      {start.Format(time.RFC3339)},
		"timeMax":      {end.Format(time.RFC3339)},
		"timeZone":     {t.location.String()},
		"singleEvents": {"true"},
		"orderBy":      {"startTime"},
		"fields":       {"nextPageToken,items(summary,start(date,dateTime),end(date,dateTime),status)"},
	}
	result := struct {
		Events []personalEvent `json:"events"`
	}{Events: []personalEvent{}}
	seenTokens := make(map[string]struct{})
	for {
		page, err := t.readEventsPage(ctx, query)
		if err != nil {
			return "", err
		}
		for _, item := range page.Items {
			if item.Status == "cancelled" {
				continue
			}
			event := personalEvent{Title: item.Summary, Start: item.Start.DateTime, End: item.End.DateTime}
			if item.Start.Date != "" {
				event.Start, event.End = item.Start.Date, item.End.Date
				event.AllDay = true
			}
			if event.Start == "" || event.End == "" {
				return "", errors.New("Google Calendar returned an event without a start or end time")
			}
			result.Events = append(result.Events, event)
		}
		if page.NextPageToken == "" {
			break
		}
		if _, seen := seenTokens[page.NextPageToken]; seen {
			return "", errors.New("Google Calendar repeated a page of results")
		}
		seenTokens[page.NextPageToken] = struct{}{}
		query.Set("pageToken", page.NextPageToken)
	}
	encoded, err := json.Marshal(result)
	return string(encoded), err
}

func (t *Tool) readEventsPage(ctx context.Context, query url.Values) (*calendarEventsPage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, primaryEventsURL+"?"+query.Encode(), nil)
	if err != nil {
		return nil, errors.New("could not create the Google Calendar request")
	}
	response, err := t.client.Do(request)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if errors.Is(err, errInvalidGrant) {
			return nil, errInvalidGrant
		}
		// HTTP errors can include the full request URL, including its page token.
		return nil, errors.New("could not reach Google Calendar")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized {
		return nil, errors.New("Google Calendar returned HTTP 401. Restart the assistant to reconnect")
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Google Calendar returned HTTP %d", response.StatusCode)
	}
	var page *calendarEventsPage
	decoder := json.NewDecoder(response.Body)
	if err := decoder.Decode(&page); err != nil || page == nil || decoder.Decode(new(any)) != io.EOF {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, errors.New("Google Calendar returned an invalid response")
	}
	return page, nil
}
