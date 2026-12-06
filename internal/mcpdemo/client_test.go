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
