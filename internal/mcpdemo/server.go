package mcpdemo

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"strconv"
)

type server struct {
	initialized bool
	ready       bool
}

// RunServer serves the demo tools over a single MCP stdio session.
func RunServer(in io.Reader, out io.Writer) error {
	stream := newWire(in, out)
	var state server
	for {
		request, _, err := stream.read()
		var response message
		switch err {
		case io.EOF:
			return nil
		case errMalformedJSON:
			response.Error = &rpcError{Code: -32700, Message: "Некорректный JSON"}
		case errInvalidMessage:
			response.Error = &rpcError{Code: -32600, Message: "Некорректный запрос JSON-RPC"}
			if validRequestID(request.ID) {
				response.ID = request.ID
			}
		case nil:
			response, err = state.handle(request)
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("чтение запроса MCP: %w", err)
		}
		if response.Error == nil && response.Result == nil {
			continue
		}
		if _, err := stream.write(response); err != nil {
			return fmt.Errorf("запись ответа MCP: %w", err)
		}
	}
}

func (s *server) handle(request message) (message, error) {
	if request.JSONRPC != jsonrpcVersion || request.Method == "" || request.Error != nil || request.Result != nil {
		var id json.RawMessage
		if validRequestID(request.ID) {
			id = request.ID
		}
		return message{ID: id, Error: &rpcError{Code: -32600, Message: "Некорректный запрос JSON-RPC"}}, nil
	}
	if request.ID == nil {
		if request.Method == "notifications/initialized" && s.initialized &&
			(request.Params == nil || isObject(request.Params)) {
			s.ready = true
		}
		return message{}, nil
	}
	if !validRequestID(request.ID) {
		return message{Error: &rpcError{Code: -32600, Message: "Некорректный идентификатор запроса"}}, nil
	}
	if request.Params != nil && !isObject(request.Params) {
		return message{ID: request.ID, Error: &rpcError{Code: -32602, Message: "Ожидался объект params"}}, nil
	}

	result, failure := s.call(request)
	response := message{ID: request.ID, Error: failure}
	if failure != nil {
		return response, nil
	}
	var err error
	response.Result, err = json.Marshal(result)
	return response, err
}

func (s *server) call(request message) (any, *rpcError) {
	switch request.Method {
	case "initialize":
		if s.initialized {
			return nil, &rpcError{Code: -32600, Message: "Сессия MCP уже инициализирована"}
		}
		var params struct {
			ProtocolVersion string                     `json:"protocolVersion"`
			Capabilities    map[string]json.RawMessage `json:"capabilities"`
			ClientInfo      implementation             `json:"clientInfo"`
		}
		if json.Unmarshal(request.Params, &params) != nil || params.ProtocolVersion == "" ||
			params.Capabilities == nil || params.ClientInfo.Name == "" || params.ClientInfo.Version == "" {
			return nil, &rpcError{Code: -32602, Message: "Некорректные параметры initialize"}
		}
		s.initialized = true
		return map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities":    map[string]any{"tools": struct{}{}},
			"serverInfo":      implementation{Name: "mcp-demo-server", Version: "0.1.0"},
		}, nil
	case "ping":
		return struct{}{}, nil
	}

	if !s.ready {
		return nil, &rpcError{Code: -32600, Message: "Сессия MCP ещё не готова"}
	}
	switch request.Method {
	case "tools/list":
		return toolList{Tools: []toolDefinition{{
			Name:        challengeName,
			Description: "Сгенерировать проверочный код из заданного количества цифр",
			InputSchema: json.RawMessage(fmt.Sprintf(
				`{"type":"object","properties":{"length":{"type":"integer","minimum":1,"maximum":%d,"default":%d}}}`,
				maxLength, defaultLength,
			)),
		}}}, nil
	case "tools/call":
		return callChallenge(request.Params)
	default:
		return nil, &rpcError{Code: -32601, Message: "Неизвестный метод MCP: " + request.Method}
	}
}

func callChallenge(raw json.RawMessage) (any, *rpcError) {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(raw, &params) != nil || params.Name == "" {
		return nil, &rpcError{Code: -32602, Message: "Некорректные параметры tools/call"}
	}
	if params.Name != challengeName {
		return nil, &rpcError{Code: -32602, Message: "Неизвестный инструмент: " + params.Name}
	}

	var arguments map[string]json.RawMessage
	if params.Arguments != nil && (json.Unmarshal(params.Arguments, &arguments) != nil || arguments == nil) {
		return nil, &rpcError{Code: -32602, Message: "Ожидался объект arguments"}
	}
	length := defaultLength
	if value, exists := arguments["length"]; exists {
		var valid bool
		length, valid = parseLength(value)
		if !valid {
			return toolResult{
				Content: []textContent{{Type: "text", Text: fmt.Sprintf("Длина должна быть целым числом от 1 до %d", maxLength)}},
				IsError: true,
			}, nil
		}
	}

	code := make([]byte, length)
	ten := big.NewInt(10)
	for index := range code {
		digit, err := rand.Int(rand.Reader, ten)
		if err != nil {
			return toolResult{
				Content: []textContent{{Type: "text", Text: "Не удалось сгенерировать код"}},
				IsError: true,
			}, nil
		}
		code[index] = '0' + byte(digit.Int64())
	}
	return toolResult{Content: []textContent{{Type: "text", Text: string(code)}}}, nil
}

func parseLength(raw json.RawMessage) (int, bool) {
	// Bound the magnitude before checking the decimal value with exact arithmetic.
	approx, err := strconv.ParseFloat(string(raw), 64)
	if err != nil || approx < 1 || approx > maxLength {
		return 0, false
	}
	value, ok := new(big.Rat).SetString(string(raw))
	if !ok || !value.IsInt() {
		return 0, false
	}
	return int(value.Num().Int64()), true
}
