package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	jobQueued             = "queued"
	jobRunning            = "running"
	jobSucceeded          = "succeeded"
	jobFailed             = "failed"
	serviceRequestTimeout = 10 * time.Second
)

type serviceBackend struct {
	baseURL      string
	token        string
	client       *http.Client
	streamClient *http.Client
	poll         bool
	pollInterval time.Duration
}

type serviceFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// JobFailedError means the accepted job has finished and must not be polled again.
type JobFailedError struct{ Cause error }

func (e *JobFailedError) Error() string { return e.Cause.Error() }
func (e *JobFailedError) Unwrap() error { return e.Cause }

func (f *serviceFailure) Error() string {
	if f.Code == "" {
		return f.Message
	}
	if f.Message == "" {
		return f.Code
	}
	return fmt.Sprintf("%s (%s)", f.Message, f.Code)
}

type serviceJob struct {
	TaskID string          `json:"task_id"`
	JobID  string          `json:"job_id"`
	Status string          `json:"status"`
	Answer *string         `json:"answer"`
	Error  *serviceFailure `json:"error"`
}

func NewService(baseURL, token string) (*serviceBackend, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("для режима service задайте OTSOOS_SERVICE_TOKEN")
	}
	base, err := url.Parse(baseURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Hostname() == "" ||
		base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return nil, errors.New("OTSOOS_SERVICE_URL должен быть абсолютным HTTP(S) адресом сервиса")
	}
	host := base.Hostname()
	if base.Scheme == "http" && !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("для OTSOOS_SERVICE_URL вне loopback используйте HTTPS")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = serviceRequestTimeout
	streamClient := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	client := *streamClient
	client.Timeout = serviceRequestTimeout
	return &serviceBackend{
		baseURL:      strings.TrimRight(base.String(), "/"),
		token:        token,
		client:       &client,
		streamClient: streamClient,
		pollInterval: time.Second,
	}, nil
}

func NewPollingService(baseURL, token string) (*serviceBackend, error) {
	service, err := NewService(baseURL, token)
	if err != nil {
		return nil, err
	}
	service.poll = true
	return service, nil
}

func (s *serviceBackend) ListTasks(ctx context.Context) ([]TaskSummary, error) {
	var response struct {
		Tasks []TaskSummary `json:"tasks"`
	}
	_, err := s.request(ctx, http.MethodGet, "/v1/tasks", nil, &response)
	return response.Tasks, err
}

func (s *serviceBackend) OpenTask(ctx context.Context, taskID string) (TaskHistory, error) {
	var response struct {
		TaskID      string `json:"task_id"`
		ActiveJobID string `json:"active_job_id"`
		Turns       []struct {
			JobID    string          `json:"job_id"`
			UserText string          `json:"user_text"`
			Status   string          `json:"status"`
			Answer   string          `json:"answer"`
			Error    *serviceFailure `json:"error"`
		} `json:"turns"`
	}
	if _, err := s.request(ctx, http.MethodGet, "/v1/tasks/"+escapeServiceID(taskID), nil, &response); err != nil {
		return TaskHistory{}, err
	}
	if response.TaskID != taskID {
		return TaskHistory{}, errors.New("сервис вернул историю другого диалога")
	}
	history := TaskHistory{
		ActiveJobID: response.ActiveJobID,
		Turns:       make([]TaskTurn, 0, len(response.Turns)),
	}
	for _, turn := range response.Turns {
		historyTurn := TaskTurn{UserText: turn.UserText, Answer: turn.Answer}
		if turn.Error != nil {
			historyTurn.Error = turn.Error.Error()
		}
		if history.ActiveJobID != "" && turn.JobID == history.ActiveJobID {
			history.ActiveJobStatus = turn.Status
		}
		history.Turns = append(history.Turns, historyTurn)
	}
	return history, nil
}

func (s *serviceBackend) SendTurn(ctx context.Context, taskID, text string, output ReplyOutput) (string, error) {
	return s.SendTurnWithRequestID(ctx, taskID, text, newServiceRequestID(), output)
}

func (s *serviceBackend) SendTurnWithRequestID(ctx context.Context, taskID, text, requestID string, output ReplyOutput) (string, error) {
	body, err := json.Marshal(struct {
		RequestID string `json:"request_id"`
		TaskID    string `json:"task_id,omitempty"`
		Text      string `json:"text"`
	}{RequestID: requestID, TaskID: taskID, Text: text})
	if err != nil {
		return "", err
	}

	var job serviceJob
	status, err := s.request(ctx, http.MethodPost, "/v1/jobs", body, &job)
	// Retry the same payload only if we didn't receive a usable acknowledgement.
	if err != nil && lostSubmissionResponse(status) && ctx.Err() == nil {
		job = serviceJob{}
		status, err = s.request(ctx, http.MethodPost, "/v1/jobs", body, &job)
		if err != nil && (lostSubmissionResponse(status) || status >= 500) {
			return "", fmt.Errorf("исход отправки неизвестен, проверьте историю через /resume: %w", err)
		}
	}
	if err != nil {
		var failure *serviceFailure
		if errors.As(err, &failure) && failure.Code == "task_busy" {
			return "", fmt.Errorf("чтобы посмотреть текущий ответ, откройте диалог через /resume: %w", err)
		}
		return "", err
	}
	if job.TaskID == "" || job.JobID == "" || (taskID != "" && job.TaskID != taskID) {
		return "", errors.New("сервис вернул некорректный task_id или job_id после отправки")
	}
	return job.TaskID, s.WatchJob(ctx, job.JobID, output)
}

func lostSubmissionResponse(status int) bool {
	return status == 0 || status == http.StatusOK || status == http.StatusAccepted
}

func newServiceRequestID() string {
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func (s *serviceBackend) WatchJob(ctx context.Context, jobID string, output ReplyOutput) error {
	if s.poll {
		return s.pollJob(ctx, jobID, output.Text)
	}
	return s.watchEventStream(ctx, jobID, output)
}

func (s *serviceBackend) pollJob(ctx context.Context, jobID string, emit Emit) error {
	path := "/v1/jobs/" + escapeServiceID(jobID)
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()
	for {
		var job serviceJob
		if _, err := s.request(ctx, http.MethodGet, path, nil, &job); err != nil {
			return err
		}
		if job.JobID != jobID {
			return errors.New("сервис вернул результат другого хода")
		}
		switch job.Status {
		case jobSucceeded:
			if job.Answer == nil {
				return errors.New("сервис не вернул ответ завершённого хода")
			}
			return emit(*job.Answer)
		case jobFailed:
			if job.Error == nil {
				return &JobFailedError{Cause: errors.New("ход завершился с ошибкой")}
			}
			return &JobFailedError{Cause: job.Error}
		case jobQueued, jobRunning:
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
		default:
			return fmt.Errorf("неизвестный статус хода %q", job.Status)
		}
	}
}

func escapeServiceID(id string) string {
	if id == "." || id == ".." {
		return strings.ReplaceAll(id, ".", "%2E")
	}
	return url.PathEscape(id)
}

func (s *serviceBackend) newRequest(ctx context.Context, method, path, accept string, body []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Accept", accept)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func (s *serviceBackend) request(ctx context.Context, method, path string, body []byte, result any) (int, error) {
	req, err := s.newRequest(ctx, method, path, "application/json", body)
	if err != nil {
		return 0, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("запрос к сервису задач: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && (method != http.MethodPost || resp.StatusCode != http.StatusAccepted) {
		return resp.StatusCode, readServiceHTTPError(resp)
	}
	if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
		return resp.StatusCode, fmt.Errorf("чтение ответа сервиса задач: %w", err)
	}
	return resp.StatusCode, nil
}

func readServiceHTTPError(resp *http.Response) error {
	var response struct {
		Error *serviceFailure `json:"error"`
	}
	if json.NewDecoder(resp.Body).Decode(&response) == nil && response.Error != nil {
		return fmt.Errorf("сервис задач вернул HTTP %d: %w", resp.StatusCode, response.Error)
	}
	return fmt.Errorf("сервис задач вернул HTTP %d", resp.StatusCode)
}
