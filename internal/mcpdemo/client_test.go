package mcpdemo

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const initResponse = `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"test","version":"1"}}}`
const listResponse = `{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"get_challenge","description":"Test","inputSchema":{"type":"object"}}]}}`
const callResponse = `{"jsonrpc":"2.0","id":3,"result":{"content":[{"type":"text","text":"07319045"}]}}`

func TestRunClient(t *testing.T) {
	for _, tracing := range []bool{false, true} {
		t.Run(fmt.Sprintf("trace=%t", tracing), func(t *testing.T) {
			ping := `{"jsonrpc":"2.0","id":"check","method":"ping"}`
			invalidPing := `{"jsonrpc":"2.0","id":"malformed","method":"ping","params":42}`
			input := strings.NewReader(strings.Join([]string{initResponse, listResponse, ping, invalidPing, callResponse, ""}, "\n"))
			var output, steps, trace bytes.Buffer
			var code string
			var err error
			if tracing {
				code, err = RunClient(input, &output, 8, &steps, &trace)
			} else {
				code, err = RunClient(input, &output, 8, &steps, nil)
			}
			if err != nil || code != "07319045" {
				t.Fatalf("code = %q, error = %v", code, err)
			}
			decoder := json.NewDecoder(&output)
			expected := []struct{ method, id string }{
				{"initialize", "1"},
				{"notifications/initialized", ""},
				{"tools/list", "2"},
				{"tools/call", "3"},
				{"", `"check"`},
				{"", `"malformed"`},
			}
			for _, want := range expected {
				var sent message
				if err := decoder.Decode(&sent); err != nil {
					t.Fatal(err)
				}
				if sent.JSONRPC != "2.0" || sent.Method != want.method || string(sent.ID) != want.id {
					t.Fatalf("outbound = %+v, want %q %q", sent, want.method, want.id)
				}
				switch sent.Method {
				case "initialize":
					var init struct {
						ProtocolVersion string          `json:"protocolVersion"`
						Capabilities    json.RawMessage `json:"capabilities"`
					}
					if err := json.Unmarshal(sent.Params, &init); err != nil {
						t.Fatal(err)
					}
					if init.ProtocolVersion != "2025-11-25" || string(init.Capabilities) != "{}" {
						t.Fatalf("invalid initialize params: %s", sent.Params)
					}
				case "tools/call":
					var params struct {
						Name      string `json:"name"`
						Arguments struct {
							Length int `json:"length"`
						} `json:"arguments"`
					}
					if err := json.Unmarshal(sent.Params, &params); err != nil {
						t.Fatal(err)
					}
					if params.Name != "get_challenge" || params.Arguments.Length != 8 {
						t.Fatalf("invalid call params: %s", sent.Params)
					}
				case "":
					if want.id == `"malformed"` {
						if sent.Error == nil || sent.Error.Code != -32602 || sent.Result != nil {
							t.Fatalf("invalid reply to malformed ping: %+v", sent)
						}
					} else if string(sent.Result) != "{}" {
						t.Fatalf("invalid ping reply: %s", sent.Result)
					}
				}
			}
			if decoder.More() {
				t.Fatal("unexpected extra outbound frames")
			}
			const expectedSteps = "Согласовали MCP 2025-11-25\nНашли инструмент get_challenge\nВызвали get_challenge, длина 8\n"
			if steps.String() != expectedSteps {
				t.Fatalf("steps = %q", steps.String())
			}
			if tracing {
				if !strings.Contains(trace.String(), "client -> server {") ||
					!strings.Contains(trace.String(), "server -> client "+initResponse) ||
					!strings.Contains(trace.String(), "server -> client "+callResponse) {
					t.Fatalf("trace is missing frames: %s", &trace)
				}
			} else if trace.Len() != 0 {
				t.Fatalf("disabled trace contained %q", trace.String())
			}
		})
	}
}

func TestRunClientFailures(t *testing.T) {
	tests := []struct{ name, responses, wantError string }{
		{"EOF", "", "EOF"},
		{"partial frame", initResponse, "unexpected EOF"},
		{"invalid frame", "nope\n", "некорректный JSON"},
		{"wrong id", strings.Replace(initResponse, `"id":1`, `"id":8`, 1) + "\n", "не совпадает"},
		{"wrong version", strings.Replace(initResponse, "2025-11-25", "2025-06-18", 1) + "\n", "2025-06-18"},
		{"missing capability", strings.Replace(initResponse, `"tools":{}`, "", 1) + "\n", "возможность tools"},
		{"missing tool", initResponse + "\n" + `{"jsonrpc":"2.0","id":2,"result":{"tools":[]}}` + "\n", "get_challenge"},
		{"tool error", initResponse + "\n" + listResponse + "\n" + `{"jsonrpc":"2.0","id":3,"result":{"content":[{"type":"text","text":"Длина должна быть от 1 до 64"}],"isError":true}}` + "\n", "Длина должна быть от 1 до 64"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			code, err := RunClient(strings.NewReader(test.responses), &output, 0, &bytes.Buffer{}, nil)
			if code != "" || err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("code = %q, error = %v, want error containing %q", code, err, test.wantError)
			}
			if test.name == "tool error" && !strings.Contains(output.String(), `"arguments":{"length":0}`) {
				t.Fatalf("invalid length was not sent: %s", &output)
			}
		})
	}
}

func TestClientListToolsPages(t *testing.T) {
	const alpha = "{\"name\":\"alpha\",\"inputSchema\":{\"type\":\"object\"}}"
	const beta = "{\"name\":\"beta\",\"inputSchema\":{\"type\":\"object\"}}"
	const first = "{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[" + alpha + "],\"nextCursor\":\"opaque/+\"}}"
	for _, tt := range []struct {
		name   string
		second string
		want   string
	}{
		{"two pages", "{\"tools\":[" + beta + "]}", ""},
		{"empty last page", "{\"tools\":[]}", ""},
		{"repeated cursor", "{\"tools\":[" + beta + "],\"nextCursor\":\"opaque/+\"}", "курсор"},
		{"duplicate tool", "{\"tools\":[" + alpha + "]}", "alpha"},
		{"missing tools", "{}", "tools"},
		{"null tools", "{\"tools\":null}", "tools"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			replies := fmt.Sprintf("%s\n%s\n{\"jsonrpc\":\"2.0\",\"id\":3,\"result\":%s}\n", initResponse, first, tt.second)
			var outbound bytes.Buffer
			c := NewClient(strings.NewReader(replies), &outbound, nil, "test")
			if version, err := c.Initialize(); version != "2025-11-25" || err != nil {
				t.Fatalf("Initialize = %q, %v", version, err)
			}
			tools, err := c.ListTools()
			if tt.want != "" {
				if tools != nil || err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("ListTools = %v, %v; want no catalog and error containing %q", tools, err, tt.want)
				}
			} else if err != nil || len(tools) == 0 || tools[0].Name != "alpha" ||
				string(tools[0].InputSchema) != "{\"type\":\"object\"}" ||
				(tt.name == "two pages" && (len(tools) != 2 || tools[1].Name != "beta")) ||
				(tt.name == "empty last page" && len(tools) != 1) {
				t.Fatalf("ListTools = %+v, %v", tools, err)
			}
			decoder := json.NewDecoder(&outbound)
			for index, expected := range []string{"initialize", "notifications/initialized", "tools/list", "tools/list"} {
				var got message
				if err := decoder.Decode(&got); err != nil || got.Method != expected {
					t.Fatalf("request %d = %+v, %v, want method %s", index, got, err, expected)
				}
				if index == 1 && got.ID != nil ||
					index == 2 && (string(got.ID) != "2" || got.Params != nil) ||
					index == 3 && (string(got.ID) != "3" || string(got.Params) != "{\"cursor\":\"opaque/+\"}") {
					t.Fatalf("request %d = %+v, params %s", index, got, got.Params)
				}
			}
		})
	}
}

func TestClientCallToolResults(t *testing.T) {
	const payload = "{\"content\":[{\"type\":\"text\",\"text\":\"time\"},{\"type\":\"image\",\"data\":\"AA==\",\"mimeType\":\"image/png\"}],\"structuredContent\":{\"timezone\":\"Europe/Moscow\"},\"isError\":true}"
	const reply = "{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":" + payload + "}"
	const failed = "{\"jsonrpc\":\"2.0\",\"id\":3,\"error\":{\"code\":-32602,\"message\":\"bad argument\"}}"
	var outbound, trace bytes.Buffer
	c := NewClient(strings.NewReader(initResponse+"\n"+reply+"\n"+failed+"\n"), &outbound, &trace, "time")
	if _, err := c.Initialize(); err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage("{\"timezone\":\"Europe/Moscow\"}")
	result, err := c.CallTool("get_current_time", args)
	if err != nil || !result.IsError || string(result.Raw) != payload ||
		string(result.StructuredContent) != string(args) || len(result.Content) != 2 {
		t.Fatalf("CallTool = %+v, %v", result, err)
	}
	if _, err := c.CallTool("get_current_time", args); err == nil ||
		!strings.Contains(err.Error(), "-32602") || !strings.Contains(err.Error(), "bad argument") {
		t.Fatalf("CallTool error = %v", err)
	}
	for _, want := range []string{
		"[time] client -> server {",
		"[time] server -> client " + reply,
		"\"arguments\":{\"timezone\":\"Europe/Moscow\"}",
		"\"name\":\"get_current_time\"",
	} {
		if !strings.Contains(trace.String(), want) {
			t.Fatalf("trace lacks %q: %s", want, &trace)
		}
	}
}

func TestClientPassesEmptyCursor(t *testing.T) {
	const first = "{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"tools\":[],\"nextCursor\":\"\"}}\n"
	const second = "{\"jsonrpc\":\"2.0\",\"id\":3,\"result\":{\"tools\":[{\"name\":\"second_page\"}]}}\n"
	var outbound bytes.Buffer
	client := NewClient(strings.NewReader(initResponse+"\n"+first+second), &outbound, nil, "")
	if _, err := client.Initialize(); err != nil {
		t.Fatal(err)
	}
	tools, err := client.ListTools()
	if err != nil || len(tools) != 1 || tools[0].Name != "second_page" ||
		!strings.Contains(outbound.String(), "\"cursor\":\"\"") {
		t.Fatalf("tools = %+v, written = %s, error = %v", tools, &outbound, err)
	}
}

func TestClientReadsLargeFrames(t *testing.T) {
	for _, tt := range []struct {
		name      string
		size      int
		oversized bool
	}{
		{"base64", 96 * 1024, false},
		{"over limit", 8 * 1024 * 1024, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			payload := "{\"content\":[{\"type\":\"image\",\"data\":\"" + strings.Repeat("A", tt.size) + "\",\"mimeType\":\"image/png\"}]}"
			response := initResponse + "\n{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":" + payload + "}\n"
			var outbound bytes.Buffer
			client := NewClient(strings.NewReader(response), &outbound, nil, "")
			if _, err := client.Initialize(); err != nil {
				t.Fatal(err)
			}
			result, err := client.CallTool("image", json.RawMessage("{}"))
			if tt.oversized {
				if err == nil || !strings.Contains(err.Error(), "8 МиБ") {
					t.Fatalf("expected frame size error, got %v", err)
				}
			} else if err != nil || string(result.Raw) != payload {
				t.Fatalf("wanted complete payload of %d bytes, got %d bytes, error %v", len(payload), len(result.Raw), err)
			}
		})
	}
}
