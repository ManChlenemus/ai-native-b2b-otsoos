package icalcalendar

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseEventsConvertsTimesAndUnfoldsTitles(t *testing.T) {
	feed := calendarFeed(
		"BEGIN:VEVENT", "UID:utc", "DTSTART:20261207T100000Z", "DURATION:PT1H",
		`SUMMARY:План\, факт\;`, ` квартал\nИтоги`, "END:VEVENT",
		"BEGIN:VEVENT", "UID:local", "DTSTART;TZID=Europe/Moscow:20261207T090000",
		"DTEND;TZID=Europe/Moscow:20261207T093000", "SUMMARY:Местное время", "END:VEVENT",
		"BEGIN:VEVENT", "UID:floating", "DTSTART:20261207T140000", "SUMMARY:Плавающее время", "END:VEVENT",
	)

	want := []event{
		{Title: "Местное время", Start: "2026-12-07T09:00:00+03:00", End: "2026-12-07T09:30:00+03:00"},
		{Title: "План, факт;квартал\nИтоги", Start: "2026-12-07T13:00:00+03:00", End: "2026-12-07T14:00:00+03:00"},
		{Title: "Плавающее время", Start: "2026-12-07T14:00:00+03:00", End: "2026-12-07T14:00:00+03:00"},
	}
	assertParsedEvents(t, feed, 7, 8, want)
}

func TestParseEventsFiltersOverlappingEventsAndCalendarDates(t *testing.T) {
	feed := calendarFeed(
		"BEGIN:VEVENT", "UID:multiday", "DTSTART;VALUE=DATE:20261206", "DTEND;VALUE=DATE:20261208",
		"SUMMARY:Выезд", "END:VEVENT",
		"BEGIN:VEVENT", "UID:allday", "DTSTART;VALUE=DATE:20261207", "SUMMARY:Выходной", "END:VEVENT",
		"BEGIN:VEVENT", "UID:crosses-midnight", "DTSTART:20261206T233000", "DTEND:20261207T003000",
		"SUMMARY:Через полночь", "END:VEVENT",
		"BEGIN:VEVENT", "UID:ends-at-start", "DTSTART:20261206T233000", "DTEND:20261207T000000",
		"SUMMARY:На границе начала", "END:VEVENT",
		"BEGIN:VEVENT", "UID:at-start", "DTSTART:20261207T000000", "SUMMARY:В начале дня", "END:VEVENT",
		"BEGIN:VEVENT", "UID:at-end", "DTSTART:20261208T000000", "SUMMARY:На следующий день", "END:VEVENT",
	)

	want := []event{
		{Title: "Выезд", Start: "2026-12-06", End: "2026-12-08", AllDay: true},
		{Title: "Через полночь", Start: "2026-12-06T23:30:00+03:00", End: "2026-12-07T00:30:00+03:00"},
		{Title: "Выходной", Start: "2026-12-07", End: "2026-12-08", AllDay: true},
		{Title: "В начале дня", Start: "2026-12-07T00:00:00+03:00", End: "2026-12-07T00:00:00+03:00"},
	}
	assertParsedEvents(t, feed, 7, 8, want)
}

func TestParseEventsAppliesRecurringDatesAndDetachedUpdates(t *testing.T) {
	feed := calendarFeed(
		"BEGIN:VEVENT", "UID:series", "DTSTART;TZID=Europe/Moscow:20261201T100000",
		"DTEND;TZID=Europe/Moscow:20261201T103000", "RRULE:FREQ=DAILY;COUNT=10",
		"RDATE;TZID=Europe/Moscow:20261212T100000", "EXDATE;TZID=Europe/Moscow:20261207T100000",
		"SUMMARY:Дежурство", "END:VEVENT",
		"BEGIN:VEVENT", "UID:series", "RECURRENCE-ID:20261208T070000Z",
		"DTSTART:20261207T150000", "DTEND:20261207T153000", "SUMMARY:Перенос", "END:VEVENT",
		"BEGIN:VEVENT", "UID:series", "RECURRENCE-ID;TZID=Europe/Moscow:20261209T100000",
		"STATUS:CANCELLED", "END:VEVENT",
		"BEGIN:VEVENT", "UID:removed", "DTSTART:20261207T140000", "STATUS:CANCELLED", "END:VEVENT",
	)

	want := []event{
		{Title: "Перенос", Start: "2026-12-07T15:00:00+03:00", End: "2026-12-07T15:30:00+03:00"},
		{Title: "Дежурство", Start: "2026-12-10T10:00:00+03:00", End: "2026-12-10T10:30:00+03:00"},
		{Title: "Дежурство", Start: "2026-12-12T10:00:00+03:00", End: "2026-12-12T10:30:00+03:00"},
	}
	assertParsedEvents(t, feed, 7, 13, want)
}

func TestParseEventsRedactsMalformedCalendarInput(t *testing.T) {
	const private = "Private calendar value"
	location := time.FixedZone("Europe/Moscow", 3*60*60)
	from := time.Date(2026, 12, 7, 0, 0, 0, 0, location)
	for _, feed := range []string{
		"not a calendar: " + private,
		calendarFeed("BEGIN:VEVENT", "UID:malformed", "DTSTART:"+private, "END:VEVENT"),
		strings.TrimSuffix(calendarFeed("BEGIN:VEVENT", "UID:truncated", "SUMMARY:"+private,
			"DTSTART:20261207T080000", "END:VEVENT"), "END:VCALENDAR\r\n"),
		calendarFeed("BEGIN:VEVENT", "UID:hourly", "SUMMARY:"+private, "DTSTART:20261207T080000",
			"RRULE:FREQ=HOURLY;COUNT=2", "END:VEVENT"),
	} {
		_, err := parseEvents(t.Context(), strings.NewReader(feed), from, from.AddDate(0, 0, 1), location)
		if err == nil || strings.Contains(err.Error(), private) {
			t.Fatalf("expected sanitized error, got %v", err)
		}
	}
}

func calendarFeed(lines ...string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//otsoos//calendar fixture//EN\r\n" +
		strings.Join(lines, "\r\n") + "\r\nEND:VCALENDAR\r\n"
}

func assertParsedEvents(t *testing.T, feed string, firstDay, untilDay int, want []event) {
	t.Helper()
	location := time.FixedZone("Europe/Moscow", 3*60*60)
	from := time.Date(2026, 12, firstDay, 0, 0, 0, 0, location)
	until := time.Date(2026, 12, untilDay, 0, 0, 0, 0, location)
	got, err := parseEvents(t.Context(), strings.NewReader(feed), from, until, location)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("events = %+v\nwant   = %+v", got, want)
	}
}
