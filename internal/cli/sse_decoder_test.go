package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReadJobEventsHandlesCRAndLongSnapshot(t *testing.T) {
	answer := strings.Repeat("строка ", 10000)
	body, err := json.Marshal(map[string]string{
		"job_id": "job_1", "status": "succeeded", "text": answer,
	})
	if err != nil {
		t.Fatal(err)
	}
	stream := "\ufeff: комментарий\r\revent: snapshot\rdata: " + string(body) +
		"\r\revent: done\rdata: {\"job_id\":\"job_1\",\"status\":\"succeeded\"}\r\r"
	var out strings.Builder
	err = readJobEvents(strings.NewReader(stream), "job_1", ReplyOutput{Text: func(text string) error {
		out.WriteString(text)
		return nil
	}})
	if err != nil || out.String() != answer {
		t.Fatalf("received %d bytes, want %d; error = %v", out.Len(), len(answer), err)
	}
}

func TestReadJobEventsRejectsTerminalEventForDifferentJob(t *testing.T) {
	stream := "event: snapshot\ndata: {\"job_id\":\"job_1\",\"status\":\"running\",\"text\":\"Начало\"}\n\n" +
		"event: done\ndata: {\"job_id\":\"job_2\",\"status\":\"succeeded\"}\n\n"
	var out strings.Builder
	err := readJobEvents(strings.NewReader(stream), "job_1", ReplyOutput{Text: func(text string) error {
		out.WriteString(text)
		return nil
	}})
	if err == nil || out.String() != "Начало" {
		t.Fatalf("received %q, want stable partial text and protocol error, error = %v", out.String(), err)
	}
}

func TestReadJobEventsRejectsEmptyTerminalError(t *testing.T) {
	stream := "event: snapshot\ndata: {\"job_id\":\"job_1\",\"status\":\"running\",\"text\":\"\"}\n\n" +
		"event: error\ndata: {\"job_id\":\"job_1\",\"status\":\"failed\",\"error\":{}}\n\n"
	err := readJobEvents(strings.NewReader(stream), "job_1", ReplyOutput{})
	if err == nil || err.Error() == "" {
		t.Fatalf("expected a visible protocol error, got %q", err)
	}
}
