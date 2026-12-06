package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigureCalendarSelectsYandexAndKeepsItsURLPrivate(t *testing.T) {
	const fixtureSecret = "fixture-calendar-secret"
	const feedURL = "https://calendar.yandex.ru/export/ics.xml?private-token=" + fixtureSecret
	for _, test := range []struct {
		name       string
		file       string
		googleFile bool
		wantTool   bool
		wantError  string
	}{
		{name: "neither provider configured"},
		{name: "Google setup checked when Yandex is absent", googleFile: true, wantError: "Google Календарь"},
		{name: "Yandex takes precedence over Google", file: " " + feedURL + "\r\n", googleFile: true, wantTool: true},
		{name: "invalid Yandex URL stays private", file: "http://calendar.yandex.ru/" + fixtureSecret, wantError: "Яндекс Календарь"},
		{name: "multiple lines rejected", file: feedURL + "\n" + feedURL, wantError: "Яндекс Календарь"},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := t.TempDir()
			t.Setenv("LOCALAPPDATA", config)
			t.Setenv("APPDATA", config)
			t.Setenv("XDG_CONFIG_HOME", config)
			t.Setenv("HOME", config)
			t.Setenv("OTSOOS_CALENDAR_TIME_ZONE", "UTC")
			if test.file != "" {
				yandexDir := filepath.Join(config, "otsoos", "yandex-calendar")
				if err := os.MkdirAll(yandexDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(yandexDir, "ical.url"), []byte(test.file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if test.googleFile {
				googleDir := filepath.Join(config, "otsoos", "google-calendar")
				if err := os.MkdirAll(googleDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(googleDir, "credentials.json"), []byte("invalid JSON"), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			tool, location, err := configureCalendar(t.Context(), io.Discard)
			if test.wantError != "" {
				if err != nil && strings.Contains(err.Error(), fixtureSecret) {
					t.Fatal("configuration error exposes the subscription URL")
				}
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("got error %v, want an error for %s", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if test.wantTool {
				if tool == nil || tool.Definition().Function.Name != "list_personal_events" || location == nil || location.String() != "UTC" {
					t.Fatal("Yandex calendar tool or timezone was not configured")
				}
			} else if tool != nil || location != nil {
				t.Fatal("calendar was configured without a provider")
			}
		})
	}
}
