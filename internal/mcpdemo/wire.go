package mcpdemo

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

const (
	protocolVersion = "2025-11-25"
	jsonrpcVersion  = "2.0"
	challengeName   = "get_challenge"
	defaultLength   = 6
	maxLength       = 64
	maxMCPFrameSize = 8 * 1024 * 1024
)

var (
	errMalformedJSON  = errors.New("некорректный JSON")
	errInvalidMessage = errors.New("ожидался объект JSON-RPC")
	errFrameTooLarge  = errors.New("сообщение MCP превышает 8 МиБ")
)

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type toolList struct {
	Tools []ToolDefinition `json:"tools"`
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResult struct {
	Content []textContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

type wire struct {
	in  *bufio.Reader
	out io.Writer
}

func newWire(in io.Reader, out io.Writer) *wire {
	return &wire{in: bufio.NewReaderSize(in, 64*1024), out: out}
}

// read returns the original frame without its newline, valid until the next read.
func (w *wire) read() (message, []byte, error) {
	line, err := w.readFrame()
	if err != nil {
		if err == io.EOF && len(line) != 0 {
			err = io.ErrUnexpectedEOF
		}
		return message{}, nil, err
	}
	raw := line[:len(line)-1]
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return message{}, raw, errMalformedJSON
	}

	var msg message
	if bytes.TrimSpace(raw)[0] != '{' || json.Unmarshal(raw, &msg) != nil {
		return msg, raw, errInvalidMessage
	}
	return msg, raw, nil
}

// readFrame keeps the common small-frame path allocation-free and bounds larger frames.
func (w *wire) readFrame() ([]byte, error) {
	first, err := w.in.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		return first, err
	}
	line := bytes.Clone(first)
	for err == bufio.ErrBufferFull {
		var part []byte
		part, err = w.in.ReadSlice('\n')
		if len(line)+len(part) > maxMCPFrameSize {
			return nil, errFrameTooLarge
		}
		line = append(line, part...)
	}
	return line, err
}

func (w *wire) write(msg message) ([]byte, error) {
	msg.JSONRPC = jsonrpcVersion
	data, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	line := append(data, '\n')
	written, err := w.out.Write(line)
	if err == nil && written != len(line) {
		err = io.ErrShortWrite
	}
	return data, err
}

func validRequestID(id json.RawMessage) bool {
	if len(id) == 0 {
		return false
	}
	if id[0] == '"' {
		return true
	}
	return (id[0] == '-' || (id[0] >= '0' && id[0] <= '9')) && !bytes.ContainsAny(id, ".eE")
}

func isObject(raw json.RawMessage) bool {
	data := bytes.TrimSpace(raw)
	return len(data) > 0 && data[0] == '{'
}
