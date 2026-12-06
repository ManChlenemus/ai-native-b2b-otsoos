package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

func (s *serviceBackend) watchEventStream(ctx context.Context, jobID string, output ReplyOutput) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	path := "/v1/jobs/" + escapeServiceID(jobID) + "/events"
	req, err := s.newRequest(ctx, http.MethodGet, path, "text/event-stream", nil)
	if err != nil {
		return err
	}
	resp, err := s.streamClient.Do(req)
	if err != nil {
		return fmt.Errorf("подключение к потоку ответа: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// An HTTP error body is ordinary JSON, so bound its read independently of the stream.
		timer := time.AfterFunc(s.client.Timeout, cancel)
		defer timer.Stop()
		return readServiceHTTPError(resp)
	}
	contentType := resp.Header.Get("Content-Type")
	if mediaType, _, err := mime.ParseMediaType(contentType); err != nil || mediaType != "text/event-stream" {
		return fmt.Errorf("сервис вернул неподходящий Content-Type для потока %q", contentType)
	}
	return readJobEvents(resp.Body, jobID, output)
}

func readJobEvents(body io.Reader, jobID string, output ReplyOutput) error {
	decoder := sseDecoder{input: bufio.NewReader(body), firstLine: true}
	var snapshotStatus string
	for {
		kind, data, err := decoder.next()
		if err != nil {
			return fmt.Errorf("поток ответа оборвался, откройте диалог через /resume: %w", err)
		}
		if snapshotStatus == "" && kind != "snapshot" {
			return errors.New("поток ответа начался без снимка состояния")
		}
		var event struct {
			JobID  string          `json:"job_id"`
			Status string          `json:"status"`
			Text   *string         `json:"text"`
			Error  *serviceFailure `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			return fmt.Errorf("чтение события SSE %q: %w", kind, err)
		}
		switch kind {
		case "snapshot":
			if snapshotStatus != "" || event.JobID != jobID || event.Text == nil {
				return errors.New("сервис вернул некорректный снимок потока")
			}
			switch event.Status {
			case jobQueued, jobRunning, jobSucceeded, jobFailed:
				snapshotStatus = event.Status
			default:
				return fmt.Errorf("неизвестный статус хода %q в снимке потока", event.Status)
			}
			if *event.Text != "" {
				if err := output.Text(*event.Text); err != nil {
					return err
				}
			} else if output.Waiting != nil && (snapshotStatus == jobQueued || snapshotStatus == jobRunning) {
				if err := output.Waiting(); err != nil {
					return err
				}
			}
		case "delta":
			if event.Text == nil || snapshotStatus == jobSucceeded || snapshotStatus == jobFailed {
				return errors.New("сервис вернул некорректный фрагмент потока")
			}
			if err := output.Text(*event.Text); err != nil {
				return err
			}
		case "done":
			if event.JobID != jobID || event.Status != jobSucceeded || snapshotStatus == jobFailed {
				return errors.New("сервис вернул некорректное событие завершения хода")
			}
			return nil
		case "error":
			if event.JobID != jobID || event.Status != jobFailed || snapshotStatus == jobSucceeded ||
				event.Error == nil || strings.TrimSpace(event.Error.Code) == "" || strings.TrimSpace(event.Error.Message) == "" {
				return errors.New("сервис вернул некорректное событие ошибки хода")
			}
			return event.Error
		default:
			return fmt.Errorf("неизвестное событие потока %q", kind)
		}
	}
}

type sseDecoder struct {
	input     *bufio.Reader
	firstLine bool
	skipLF    bool
}

func (d *sseDecoder) next() (string, string, error) {
	var kind string
	var data strings.Builder
	for {
		line, err := d.line()
		if err != nil {
			return "", "", err
		}
		if d.firstLine {
			line = strings.TrimPrefix(line, "\ufeff")
			d.firstLine = false
		}
		if line == "" {
			if data.Len() != 0 {
				return kind, strings.TrimSuffix(data.String(), "\n"), nil
			}
			kind = ""
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			kind = value
		case "data":
			data.WriteString(value)
			data.WriteByte('\n')
		}
	}
}

// CR ends a line immediately. A following LF is part of the same delimiter.
func (d *sseDecoder) line() (string, error) {
	var line strings.Builder
	for {
		b, err := d.input.ReadByte()
		if err != nil {
			return "", err
		}
		if d.skipLF {
			d.skipLF = false
			if b == '\n' {
				continue
			}
		}
		switch b {
		case '\r':
			d.skipLF = true
			return line.String(), nil
		case '\n':
			return line.String(), nil
		default:
			line.WriteByte(b)
		}
	}
}
