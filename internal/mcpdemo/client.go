package mcpdemo

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
)

type Client struct {
	stream   *wire
	trace    io.Writer
	serverID string
	nextID   int
}

// NewClient uses the streams of one MCP session. The caller owns their lifetime.
func NewClient(in io.Reader, out io.Writer, trace io.Writer, serverID string) *Client {
	return &Client{stream: newWire(in, out), trace: trace, serverID: serverID}
}

type CallResult struct {
	Content           []json.RawMessage `json:"content"`
	StructuredContent json.RawMessage   `json:"structuredContent"`
	IsError           bool              `json:"isError"`
	Raw               json.RawMessage   `json:"-"`
}

func (c *Client) Initialize() (string, error) {
	var initialized struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
		ServerInfo      implementation             `json:"serverInfo"`
	}
	err := c.request("initialize", map[string]any{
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
	if err := c.send(message{Method: "notifications/initialized"}); err != nil {
		return "", fmt.Errorf("notifications/initialized: %w", err)
	}
	return initialized.ProtocolVersion, nil
}

func (c *Client) ListTools() ([]ToolDefinition, error) {
	tools := []ToolDefinition{}
	names := make(map[string]bool)
	cursors := make(map[string]bool)
	var params any
	for {
		var page struct {
			Tools      []ToolDefinition `json:"tools"`
			NextCursor *string          `json:"nextCursor"`
		}
		if err := c.request("tools/list", params, &page); err != nil {
			return nil, err
		}
		if page.Tools == nil {
			return nil, errors.New("tools/list: ожидался массив tools")
		}
		for _, tool := range page.Tools {
			if tool.Name == "" || names[tool.Name] {
				return nil, fmt.Errorf("tools/list: пустое или повторяющееся имя инструмента %q", tool.Name)
			}
			names[tool.Name] = true
		}
		tools = append(tools, page.Tools...)
		if page.NextCursor == nil {
			return tools, nil
		}
		if cursors[*page.NextCursor] {
			return nil, errors.New("tools/list: сервер повторил курсор")
		}
		cursors[*page.NextCursor] = true
		params = map[string]string{"cursor": *page.NextCursor}
	}
}

func (c *Client) CallTool(name string, arguments json.RawMessage) (CallResult, error) {
	var result CallResult
	err := c.request("tools/call", map[string]any{"name": name, "arguments": arguments}, &result.Raw)
	if err != nil {
		return CallResult{}, err
	}
	if err := json.Unmarshal(result.Raw, &result); err != nil {
		return CallResult{}, fmt.Errorf("tools/call: декодирование результата: %w", err)
	}
	return result, nil
}

// RunClient discovers and calls the demo tool over one MCP stdio session.
// The caller owns the streams and the lifetime of the server process.
func RunClient(in io.Reader, out io.Writer, length int, steps io.Writer, trace io.Writer) (string, error) {
	session := NewClient(in, out, trace, "")
	version, err := session.Initialize()
	if err != nil {
		return "", err
	}
	fmt.Fprintln(steps, "Согласовали MCP "+version)

	tools, err := session.ListTools()
	if err != nil {
		return "", err
	}
	var toolName string
	for _, tool := range tools {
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

	arguments := json.RawMessage(fmt.Sprintf("{\"length\":%d}", length))
	called, err := session.CallTool(toolName, arguments)
	if err != nil {
		return "", err
	}
	var result toolResult
	if err := json.Unmarshal(called.Raw, &result); err != nil {
		return "", fmt.Errorf("tools/call: декодирование результата: %w", err)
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

func (c *Client) send(msg message) error {
	raw, err := c.stream.write(msg)
	if err == nil {
		c.traceMessage("client -> server", raw)
	}
	return err
}

func (c *Client) request(method string, params any, result any) error {
	c.nextID++
	request := message{Method: method, ID: json.RawMessage(strconv.Itoa(c.nextID))}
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

func (c *Client) receive(id json.RawMessage, result any) error {
	for {
		msg, raw, err := c.stream.read()
		if raw != nil {
			c.traceMessage("server -> client", raw)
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

func (c *Client) traceMessage(direction string, raw []byte) {
	if c.trace == nil {
		return
	}
	if c.serverID == "" {
		fmt.Fprintf(c.trace, "%s %s\n", direction, raw)
		return
	}
	fmt.Fprintf(c.trace, "[%s] %s %s\n", c.serverID, direction, raw)
}
