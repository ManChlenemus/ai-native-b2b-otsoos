package mcp

import (
	"encoding/json"
	"strings"
	"testing"

	"otsoos/internal/mcpdemo"
)

func TestFormatResult(t *testing.T) {
	text := json.RawMessage("{\"type\":\"text\",\"text\":\"07319045\"}")
	image := json.RawMessage("{\"type\":\"image\",\"data\":\"AA==\",\"mimeType\":\"image/png\"}")
	structured := json.RawMessage("{\"timezone\":\"Europe/Moscow\"}")
	mixed := json.RawMessage("{\"content\":[" + string(text) + "," + string(image) + "]}")
	for _, tt := range []struct {
		name   string
		result mcpdemo.CallResult
		want   string
		cause  string
	}{
		{"text keeps zero", mcpdemo.CallResult{Content: []json.RawMessage{text}}, "07319045", ""},
		{"structured first", mcpdemo.CallResult{Content: []json.RawMessage{text}, StructuredContent: structured}, string(structured), ""},
		{"mixed keeps raw result", mcpdemo.CallResult{Content: []json.RawMessage{text, image}, Raw: mixed}, string(mixed), ""},
		{"tool error", mcpdemo.CallResult{Content: []json.RawMessage{json.RawMessage("{\"type\":\"text\",\"text\":\"длина от 1 до 64\"}")}, IsError: true}, "", "длина от 1 до 64"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FormatResult(tt.result)
			if got != tt.want || (tt.cause == "" && err != nil) ||
				(tt.cause != "" && (err == nil || !strings.Contains(err.Error(), tt.cause))) {
				t.Fatalf("FormatResult = %q, %v; want %q and cause %q", got, err, tt.want, tt.cause)
			}
		})
	}
}
