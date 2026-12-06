package mcpdemo

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
)

type client struct {
	stream *wire
	trace  io.Writer
}

// RunClient discovers and calls the demo tool over one MCP stdio session.
// The caller owns the streams and the lifetime of the server process.
func RunClient(in io.Reader, out io.Writer, length int, steps io.Writer, trace io.Writer) (string, error) {
	session := client{stream: newWire(in, out), trace: trace}
	var initialized struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
		ServerInfo      implementation             `json:"serverInfo"`
	}
	err := session.request(1, "initialize", map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    struct{}{},
		"clientInfo":      implementation{Name: "mcp-demo-client", Version: "0.1.0"},
	}, &initialized)
	if err != nil {
		return "", err
	}
	if initialized.ProtocolVersion != protocolVersion {
		return "", fmt.Errorf("сервер выбрал версию MCP %q, ожидалась %s", initialized.ProtocolVersion, protocolVersion)
	}
	if !isObject(initialized.Capabilities["tools"]) {
		return "", errors.New("сервер MCP не объявил возможность tools")
	}
	if initialized.ServerInfo.Name == "" || initialized.ServerInfo.Version == "" {
		return "", errors.New("сервер MCP не передал сведения о себе")
	}
	if err := session.send(message{Method: "notifications/initialized"}); err != nil {
		return "", fmt.Errorf("notifications/initialized: %w", err)
	}
	fmt.Fprintln(steps, "Согласовали MCP "+initialized.ProtocolVersion)

	var listed toolList
	if err := session.request(2, "tools/list", nil, &listed); err != nil {
		return "", err
	}
	var toolName string
	for _, tool := range listed.Tools {
		if tool.Name == challengeName {
			toolName = tool.Name
			break
		}
	}
	if toolName == "" {
		return "", fmt.Errorf("сервер MCP не предоставил инструмент %s", challengeName)
	}
	fmt.Fprintln(steps, "Нашли инструмент "+toolName)
	fmt.Fprintf(steps, "Вызвали %s, длина %d\n", toolName, length)

	var result toolResult
	if err := session.request(3, "tools/call", map[string]any{
		"name":      toolName,
		"arguments": map[string]int{"length": length},
	}, &result); err != nil {
		return "", err
	}
	if result.IsError {
		for _, content := range result.Content {
			if content.Type == "text" && content.Text != "" {
				return "", fmt.Errorf("инструмент %s: %s", toolName, content.Text)
			}
		}
		return "", fmt.Errorf("инструмент %s завершился с ошибкой", toolName)
	}
	if len(result.Content) != 1 || result.Content[0].Type != "text" {
		return "", fmt.Errorf("инструмент %s вернул неожиданный формат результата", toolName)
	}
	code := result.Content[0].Text
	if len(code) != length || length < 1 || length > maxLength {
		return "", fmt.Errorf("инструмент %s вернул код неожиданной длины", toolName)
	}
	for _, digit := range code {
		if digit < '0' || digit > '9' {
			return "", fmt.Errorf("инструмент %s вернул код, содержащий нецифровой символ", toolName)
		}
	}
	return code, nil
}

func (c *client) send(msg message) error {
	raw, err := c.stream.write(msg)
	if err == nil && c.trace != nil {
		fmt.Fprintf(c.trace, "client -> server %s\n", raw)
	}
	return err
}

func (c *client) request(id int, method string, params any, result any) error {
	request := message{Method: method, ID: json.RawMessage(strconv.Itoa(id))}
	if params != nil {
		var err error
		request.Params, err = json.Marshal(params)
		if err != nil {
			return fmt.Errorf("%s: кодирование параметров: %w", method, err)
		}
	}
	if err := c.send(request); err != nil {
		return fmt.Errorf("%s: отправка запроса: %w", method, err)
	}
	if err := c.receive(request.ID, result); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	return nil
}

func (c *client) receive(id json.RawMessage, result any) error {
	for {
		msg, raw, err := c.stream.read()
		if raw != nil && c.trace != nil {
			fmt.Fprintf(c.trace, "server -> client %s\n", raw)
		}
		if err != nil {
			return fmt.Errorf("чтение ответа: %w", err)
		}
		if msg.JSONRPC != jsonrpcVersion {
			return errors.New("некорректная версия JSON-RPC в ответе")
		}
		if msg.Method != "" {
			if msg.Result != nil || msg.Error != nil {
				return errors.New("входящее сообщение JSON-RPC содержит метод и ответ")
			}
			if msg.ID == nil {
				continue
			}
			if !validRequestID(msg.ID) {
				return errors.New("некорректный идентификатор входящего запроса")
			}
			reply := message{ID: msg.ID}
			switch {
			case msg.Params != nil && !isObject(msg.Params):
				reply.Error = &rpcError{Code: -32602, Message: "Ожидался объект params"}
			case msg.Method == "ping":
				reply.Result = json.RawMessage("{}")
			default:
				reply.Error = &rpcError{Code: -32601, Message: "Неизвестный метод MCP: " + msg.Method}
			}
			if err := c.send(reply); err != nil {
				return fmt.Errorf("отправка ответа на %s: %w", msg.Method, err)
			}
			continue
		}
		if !bytes.Equal(msg.ID, id) {
			return fmt.Errorf("идентификатор ответа %s не совпадает с %s", msg.ID, id)
		}
		if msg.Error != nil && msg.Result == nil {
			return fmt.Errorf("ошибка JSON-RPC %d: %s", msg.Error.Code, msg.Error.Message)
		}
		if msg.Error != nil || !isObject(msg.Result) {
			return errors.New("некорректный результат JSON-RPC")
		}
		if err := json.Unmarshal(msg.Result, result); err != nil {
			return fmt.Errorf("декодирование результата: %w", err)
		}
		return nil
	}
}
