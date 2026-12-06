package icalcalendar

import (
	"context"
	"errors"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	ics "github.com/arran4/golang-ical"
	"github.com/teambition/rrule-go"
)

const dateLayout = "20060102"

var (
	errCalendarFormat = errors.New("лента календаря не соответствует формату iCalendar")
	errCalendarEvent  = errors.New("в ленте календаря есть событие с некорректным или неподдерживаемым расписанием")
	icalDuration      = regexp.MustCompile(`^\+?P(?:(\d+)W|(?:(\d+)D)?(?:T((?:\d+H)?(?:\d+M)?(?:\d+S)?))?)$`)
)

type calendarGroup struct {
	master   *ics.VEvent
	detached []*ics.VEvent
}

type calendarTiming struct {
	start time.Time
	days  int
	clock time.Duration
	isDay bool
}

func (timing calendarTiming) endAt(start time.Time) time.Time {
	if timing.days != 0 {
		start = start.AddDate(0, 0, timing.days)
	}
	return start.Add(timing.clock)
}

type occurrence struct {
	start time.Time
	end   time.Time
	title string
	isDay bool
}

func parseEvents(ctx context.Context, input io.Reader, from, until time.Time, location *time.Location) ([]event, error) {
	// The library accepts EOF before END:VCALENDAR, so require that marker explicitly.
	var complete bool
	calendar, err := ics.ParseCalendarWithOptions(input, ics.WithPropertyParser(func(line ics.ContentLine) (*ics.BaseProperty, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		property, err := ics.ParseProperty(line)
		if property != nil && property.IANAToken == "END" && property.Value == "VCALENDAR" {
			complete = true
		}
		return property, err
	}))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || !complete {
		return nil, errCalendarFormat
	}

	result := make([]event, 0)
	for _, property := range calendar.CalendarProperties {
		if property.IANAToken == string(ics.PropertyMethod) && strings.EqualFold(property.Value, "CANCEL") {
			return result, nil
		}
	}

	groupsByID := make(map[string]*calendarGroup)
	var groups []*calendarGroup
	for _, source := range calendar.Events() {
		id := eventProperty(source, ics.ComponentPropertyUniqueId)
		group := groupsByID[id]
		if group == nil {
			group = &calendarGroup{}
			groups = append(groups, group)
			if id != "" {
				groupsByID[id] = group
			}
		}
		if source.GetProperty(ics.ComponentPropertyRecurrenceId) != nil {
			group.detached = append(group.detached, source)
			continue
		}
		group.master = newerRevision(group.master, source)
	}

	var occurrences []occurrence
	for _, group := range groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := expandGroup(ctx, group, from, until, location, &occurrences); err != nil {
			return nil, err
		}
	}
	sort.Slice(occurrences, func(i, j int) bool {
		left, right := occurrences[i], occurrences[j]
		if !left.start.Equal(right.start) {
			return left.start.Before(right.start)
		}
		if left.isDay != right.isDay {
			return left.isDay
		}
		if !left.end.Equal(right.end) {
			return left.end.Before(right.end)
		}
		return left.title < right.title
	})
	for _, item := range occurrences {
		layout := time.RFC3339
		if item.isDay {
			layout = time.DateOnly
		}
		result = append(result, event{
			Title:  item.title,
			Start:  item.start.In(location).Format(layout),
			End:    item.end.In(location).Format(layout),
			AllDay: item.isDay,
		})
	}
	return result, nil
}

func expandGroup(ctx context.Context, group *calendarGroup, from, until time.Time, location *time.Location, results *[]occurrence) error {
	var timing calendarTiming
	var title string
	if group.master != nil {
		if isCancelled(group.master) {
			return nil
		}
		var err error
		timing, err = parseTiming(group.master, location, timing)
		if err != nil {
			return err
		}
		title = eventProperty(group.master, ics.ComponentPropertySummary)
	}

	revisions := make(map[int64]*ics.VEvent, len(group.detached))
	seen := make(map[int64]bool)
	for _, source := range group.detached {
		property := source.GetProperty(ics.ComponentPropertyRecurrenceId)
		if len(property.ICalParameters["RANGE"]) != 0 {
			return errCalendarEvent
		}
		start, _, err := parseEventTime(property, property.Value, location)
		if err != nil {
			return err
		}
		revisions[start.Unix()] = newerRevision(revisions[start.Unix()], source)
		seen[start.Unix()] = true
	}
	for _, source := range revisions {
		if isCancelled(source) {
			continue
		}
		override, err := parseTiming(source, location, timing)
		if err != nil {
			return err
		}
		overrideTitle := title
		if property := source.GetProperty(ics.ComponentPropertySummary); property != nil {
			overrideTitle = property.Value
		}
		appendOccurrence(results, override, override.start, overrideTitle, from, until)
	}
	if group.master == nil {
		return nil
	}
	if group.master.GetProperty(ics.ComponentPropertyExrule) != nil {
		return errCalendarEvent
	}

	if err := visitDates(group.master, ics.ComponentPropertyExdate, location, timing.isDay, func(start time.Time) {
		seen[start.Unix()] = true
	}); err != nil {
		return err
	}
	include := func(start time.Time) {
		if !seen[start.Unix()] && appendOccurrence(results, timing, start, title, from, until) {
			seen[start.Unix()] = true
		}
	}
	include(timing.start)
	if err := visitDates(group.master, ics.ComponentPropertyRdate, location, timing.isDay, include); err != nil {
		return err
	}
	for _, property := range group.master.GetProperties(ics.ComponentPropertyRrule) {
		if err := visitRule(ctx, property.Value, timing, until, include); err != nil {
			return err
		}
	}
	return nil
}

func newerRevision(previous, candidate *ics.VEvent) *ics.VEvent {
	if previous == nil {
		return candidate
	}
	previousSequence, _ := strconv.Atoi(eventProperty(previous, ics.ComponentPropertySequence))
	candidateSequence, _ := strconv.Atoi(eventProperty(candidate, ics.ComponentPropertySequence))
	if candidateSequence >= previousSequence {
		return candidate
	}
	return previous
}

func eventProperty(source *ics.VEvent, property ics.ComponentProperty) string {
	if value := source.GetProperty(property); value != nil {
		return value.Value
	}
	return ""
}

func isCancelled(source *ics.VEvent) bool {
	return strings.EqualFold(eventProperty(source, ics.ComponentPropertyStatus), "CANCELLED")
}

func visitDates(source *ics.VEvent, kind ics.ComponentProperty, location *time.Location, isDay bool, visit func(time.Time)) error {
	for _, property := range source.GetProperties(kind) {
		for _, value := range strings.Split(property.Value, ",") {
			start, date, err := parseEventTime(property, value, location)
			if err != nil || date != isDay {
				return errCalendarEvent
			}
			visit(start)
		}
	}
	return nil
}

func visitRule(ctx context.Context, value string, timing calendarTiming, until time.Time, visit func(time.Time)) error {
	start := timing.start
	option, err := rrule.StrToROptionInLocation(strings.ToUpper(value), start.Location())
	// The library can loop without yielding while resolving incompatible sub-day filters.
	if err != nil || option.Freq > rrule.DAILY {
		return errCalendarEvent
	}
	if timing.isDay && len(option.Byhour)+len(option.Byminute)+len(option.Bysecond) != 0 {
		return errCalendarEvent
	}
	if !start.Before(until) {
		return nil
	}
	option.Dtstart = start
	// An interval this large already advances beyond iCalendar's four-digit years.
	option.Interval = min(option.Interval, 3_660_000)
	if option.Until.IsZero() || option.Until.After(until) {
		option.Until = until
	}
	rule, err := rrule.NewRRule(*option)
	if err != nil {
		return errCalendarEvent
	}
	next := rule.Iterator()
	// Bound the work from calendars with unusually dense, long-running rules.
	for examined := 0; examined < 100_000; examined++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		date, ok := next()
		if !ok || !date.Before(until) {
			return nil
		}
		visit(date)
	}
	return errCalendarEvent
}

func parseTiming(source *ics.VEvent, location *time.Location, inherited calendarTiming) (calendarTiming, error) {
	property := source.GetProperty(ics.ComponentPropertyDtStart)
	if property == nil {
		return calendarTiming{}, errCalendarEvent
	}
	start, isDay, err := parseEventTime(property, property.Value, location)
	if err != nil {
		return calendarTiming{}, err
	}
	timing := calendarTiming{start: start, isDay: isDay}
	endProperty := source.GetProperty(ics.ComponentPropertyDtEnd)
	durationProperty := source.GetProperty(ics.ComponentPropertyDuration)
	switch {
	case endProperty != nil && durationProperty != nil:
		return calendarTiming{}, errCalendarEvent
	case endProperty != nil:
		end, endIsDay, err := parseEventTime(endProperty, endProperty.Value, location)
		if err != nil || endIsDay != isDay || end.Before(start) {
			return calendarTiming{}, errCalendarEvent
		}
		if isDay {
			timing.days = int((dateUnix(end) - dateUnix(start)) / 86400)
		} else {
			timing.clock = end.Sub(start)
		}
	case durationProperty != nil:
		timing.days, timing.clock, err = parseDuration(durationProperty.Value)
		if err != nil || (isDay && timing.clock != 0) {
			return calendarTiming{}, errCalendarEvent
		}
	case !inherited.start.IsZero() && inherited.isDay == isDay:
		timing.days, timing.clock = inherited.days, inherited.clock
	case isDay:
		timing.days = 1
	}
	return timing, nil
}

func dateUnix(value time.Time) int64 {
	year, month, day := value.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Unix()
}

func parseDuration(value string) (int, time.Duration, error) {
	match := icalDuration.FindStringSubmatch(value)
	if match == nil || strings.HasSuffix(value, "T") {
		return 0, 0, errCalendarEvent
	}
	var days int64
	var clock time.Duration
	var err error
	switch {
	case match[1] != "":
		days, err = strconv.ParseInt(match[1], 10, 32)
		days *= 7
	case match[2] != "":
		days, err = strconv.ParseInt(match[2], 10, 32)
	}
	if err != nil || days > 3_652_058 {
		return 0, 0, errCalendarEvent
	}
	if match[3] != "" {
		clock, err = time.ParseDuration(strings.ToLower(match[3]))
	}
	if err != nil || (days == 0 && clock == 0) {
		return 0, 0, errCalendarEvent
	}
	return int(days), clock, nil
}

func parseEventTime(property *ics.IANAProperty, value string, location *time.Location) (time.Time, bool, error) {
	isDay := property.GetValueType() == ics.ValueDataTypeDate || len(value) == len(dateLayout)
	layout := "20060102T150405"
	switch {
	case isDay:
		layout = dateLayout
	case strings.HasSuffix(value, "Z"):
		layout += "Z"
		location = time.UTC
	default:
		if zones := property.ICalParameters[string(ics.ParameterTzid)]; len(zones) != 0 {
			zone, err := time.LoadLocation(zones[0])
			if err != nil || len(zones) != 1 {
				return time.Time{}, false, errCalendarEvent
			}
			location = zone
		}
	}
	parsed, err := time.ParseInLocation(layout, value, location)
	if err != nil {
		return time.Time{}, false, errCalendarEvent
	}
	return parsed, isDay, nil
}

func appendOccurrence(results *[]occurrence, timing calendarTiming, start time.Time, title string, from, until time.Time) bool {
	if !start.Before(until) {
		return false
	}
	end := timing.endAt(start)
	if end.Before(from) || (end.Equal(from) && start.Before(from)) {
		return false
	}
	*results = append(*results, occurrence{start: start, end: end, title: title, isDay: timing.isDay})
	return true
}
