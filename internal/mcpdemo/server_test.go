package mcpdemo

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

func TestRunServer(t *testing.T) {
	tests := []struct {
		name       string
		args       string
		wantLength int
	}{
		{name: "explicit", args: `{"length":8}`, wantLength: 8},
		{name: "decimal integer", args: `{"length":8.0}`, wantLength: 8},
		{name: "scientific integer", args: `{"length":8e0}`, wantLength: 8},
		{name: "fraction close to an integer", args: `{"length":8.00000000000000001}`},
		{name: "numeric string", args: `{"length":"8"}`},
		{name: "defaults", args: `{}`, wantLength: 6},
		{name: "zero", args: `{"length":0}`},
		{name: "null", args: `{"length":null}`},
		{name: "above limit", args: `{"length":65}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			input := strings.Join([]string{
				`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
				`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
				`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
				`{"jsonrpc":"2.0","id":"ping-1","method":"ping"}`,
				`{"jsonrpc":"2.0","id":3,"method":"unknown"}`,
				fmt.Sprintf(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_challenge","arguments":%s}}`, test.args),
			}, "\n") + "\n"
			var output bytes.Buffer
			if err := RunServer(strings.NewReader(input), &output); err != nil {
				t.Fatal(err)
			}
			type reply struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Result  json.RawMessage `json:"result"`
				Error   *struct {
					Code int `json:"code"`
				} `json:"error"`
			}
			scanner := bufio.NewScanner(&output)
			next := func(id string) reply {
				t.Helper()
				if !scanner.Scan() {
					t.Fatalf("missing response for id %s: %v", id, scanner.Err())
				}
				var response reply
				if err := json.Unmarshal(scanner.Bytes(), &response); err != nil {
					t.Fatal(err)
				}
				if response.JSONRPC != "2.0" || string(response.ID) != id {
					t.Fatalf("unexpected response: %s", scanner.Bytes())
				}
				return response
			}

			var initialized struct {
				ProtocolVersion string                     `json:"protocolVersion"`
				Capabilities    map[string]json.RawMessage `json:"capabilities"`
			}
			if err := json.Unmarshal(next("1").Result, &initialized); err != nil {
				t.Fatal(err)
			}
			if initialized.ProtocolVersion != "2025-11-25" || string(initialized.Capabilities["tools"]) != "{}" {
				t.Fatalf("unexpected capabilities: %+v", initialized)
			}

			var listed struct {
				Tools []struct {
					Name        string `json:"name"`
					InputSchema struct {
						Properties map[string]struct {
							Type    string `json:"type"`
							Minimum int    `json:"minimum"`
							Maximum int    `json:"maximum"`
							Default int    `json:"default"`
						} `json:"properties"`
					} `json:"inputSchema"`
				} `json:"tools"`
			}
			if err := json.Unmarshal(next("2").Result, &listed); err != nil {
				t.Fatal(err)
			}
			if len(listed.Tools) != 1 || listed.Tools[0].Name != "get_challenge" {
				t.Fatalf("unexpected tools: %+v", listed.Tools)
			}
			length := listed.Tools[0].InputSchema.Properties["length"]
			if length.Type != "integer" || length.Minimum != 1 || length.Maximum != 64 || length.Default != 6 {
				t.Fatalf("unexpected length schema: %+v", length)
			}

			if ping := next(`"ping-1"`); string(ping.Result) != "{}" {
				t.Fatalf("unexpected ping response: %s", ping.Result)
			}
			if failure := next("3"); failure.Error == nil || failure.Error.Code != -32601 {
				t.Fatalf("unexpected unknown method response: %+v", failure)
			}
			var called struct {
				IsError bool `json:"isError"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			}
			if err := json.Unmarshal(next("4").Result, &called); err != nil {
				t.Fatal(err)
			}
			if len(called.Content) != 1 || called.Content[0].Type != "text" {
				t.Fatalf("unexpected tool result: %+v", called)
			}
			if test.wantLength == 0 {
				if !called.IsError || !strings.Contains(called.Content[0].Text, "от 1 до 64") {
					t.Fatalf("expected a tool error, got %+v", called)
				}
			} else if called.IsError || !regexp.MustCompile(fmt.Sprintf("^[0-9]{%d}$", test.wantLength)).MatchString(called.Content[0].Text) {
				t.Fatalf("expected %d digits, got %+v", test.wantLength, called)
			}
			if scanner.Scan() || scanner.Err() != nil {
				t.Fatalf("unexpected extra data: %q (%v)", scanner.Text(), scanner.Err())
			}
		})
	}
}

func TestRunServerRejectsMalformedParams(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":false}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping","params":42}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/list"}`,
		"",
	}, "\n")
	var output bytes.Buffer
	if err := RunServer(strings.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(&output)
	expected := []struct{ id, code int }{{1, 0}, {2, -32600}, {3, -32602}, {4, 0}}
	for _, want := range expected {
		var response message
		if err := decoder.Decode(&response); err != nil {
			t.Fatal(err)
		}
		if string(response.ID) != fmt.Sprint(want.id) {
			t.Fatalf("expected response %d, got id %s", want.id, response.ID)
		}
		if want.code == 0 {
			if response.Error != nil || !isObject(response.Result) {
				t.Fatalf("expected result, got %+v", response)
			}
		} else if response.Error == nil || response.Error.Code != want.code {
			t.Fatalf("expected error %d, got %+v", want.code, response)
		}
	}
	if decoder.More() {
		t.Fatal("unexpected extra response")
	}
}
