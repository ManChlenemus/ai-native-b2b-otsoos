package icalcalendar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"otsoos/internal/agent"
)

const maxFeedSize = 16 << 20

type event struct {
	Title  string `json:"title"`
	Start  string `json:"start"`
	End    string `json:"end"`
	AllDay bool   `json:"all_day"`
}

// Tool reads a Yandex Calendar iCal subscription.
type Tool struct {
	feedURL  string
	client   *http.Client
	location *time.Location
}

// NewTool configures a feed without making a request or exposing its secret URL.
func NewTool(feedURL string, location *time.Location) (*Tool, error) {
	feed, err := url.Parse(strings.TrimSpace(feedURL))
	if err != nil || feed.Scheme != "https" || feed.User != nil || feed.Fragment != "" ||
		(feed.Port() != "" && feed.Port() != "443") {
		return nil, errors.New("используй HTTPS-ссылку iCal из настроек Яндекс Календаря")
	}
	switch strings.ToLower(feed.Hostname()) {
	case "calendar.yandex.ru", "calendar.yandex.com":
	default:
		return nil, errors.New("ссылка iCal должна вести на Яндекс Календарь")
	}
	if location == nil {
		location = time.UTC
	}
	return &Tool{
		feedURL: feed.String(),
		client: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		location: location,
	}, nil
}

func (t *Tool) Definition() agent.Definition {
	return agent.Definition{Type: "function", Function: agent.FunctionDefinition{
		Name:        "list_personal_events",
		Description: "Read events overlapping a local date range on the connected personal calendar. All-day event end dates are exclusive.",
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

func (t *Tool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var request struct {
		StartDate string `json:"start_date"`
		EndDate   string `json:"end_date"`
	}
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.DisallowUnknownFields()
	if !json.Valid(args) || decoder.Decode(&request) != nil {
		return "", errors.New("передай start_date и end_date в формате YYYY-MM-DD")
	}
	from, err := time.ParseInLocation(time.DateOnly, request.StartDate, t.location)
	if err != nil || from.Format(time.DateOnly) != request.StartDate {
		return "", errors.New("start_date должна быть локальной датой в формате YYYY-MM-DD")
	}
	until, err := time.ParseInLocation(time.DateOnly, request.EndDate, t.location)
	if err != nil || until.Format(time.DateOnly) != request.EndDate {
		return "", errors.New("end_date должна быть локальной датой в формате YYYY-MM-DD")
	}
	if !until.After(from) {
		return "", errors.New("end_date должна быть позже start_date")
	}

	data, err := t.download(ctx)
	if err != nil {
		return "", err
	}
	events, err := parseEvents(ctx, bytes.NewReader(data), from, until, t.location)
	if err != nil {
		return "", err
	}
	if events == nil {
		events = []event{}
	}
	result, err := json.Marshal(struct {
		Events []event `json:"events"`
	}{Events: events})
	return string(result), err
}

func (t *Tool) download(ctx context.Context) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, t.feedURL, nil)
	if err != nil {
		return nil, errors.New("не удалось подготовить запрос к Яндекс Календарю")
	}
	request.Header.Set("Accept", "text/calendar")
	request.Header.Set("Cache-Control", "no-cache")
	response, err := t.client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("не удалось получить события из Яндекс Календаря")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Яндекс Календарь ответил HTTP %d. Проверь ссылку iCal", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxFeedSize+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("не удалось прочитать ответ Яндекс Календаря")
	}
	if len(data) > maxFeedSize {
		return nil, errors.New("лента Яндекс Календаря больше 16 МБ")
	}
	return data, nil
}
