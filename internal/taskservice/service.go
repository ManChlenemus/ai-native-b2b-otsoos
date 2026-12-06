package taskservice

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/propagation"

	"otsoos/internal/agent"
	"otsoos/internal/observability"
)

type Engine func(context.Context, []agent.Message) (string, error)
type taskIDKey struct{}
type Failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
type Job struct {
	TaskID         string    `json:"task_id"`
	JobID          string    `json:"job_id"`
	Status         string    `json:"status"`
	Answer         *string   `json:"answer"`
	Error          *Failure  `json:"error"`
	UserText       string    `json:"user_text,omitempty"`
	RequestID      string    `json:"request_id,omitempty"`
	OriginalTaskID string    `json:"original_task_id,omitempty"`
	CreatedAt      time.Time `json:"created_at,omitempty"`
}
type Task struct {
	ID        string    `json:"task_id"`
	Title     string    `json:"title"`
	UpdatedAt time.Time `json:"updated_at"`
	Jobs      []string  `json:"jobs"`
}
type state struct {
	Jobs         map[string]*Job   `json:"jobs"`
	Tasks        map[string]*Task  `json:"tasks"`
	Requests     map[string]string `json:"requests"`
	TraceParents map[string]string `json:"trace_parents,omitempty"`
	Queue        []string          `json:"queue"`
}
type Service struct {
	mu          sync.Mutex
	state       state
	path, token string
	engine      Engine
	recorder    *observability.Recorder
	notify      chan struct{}
	work        chan struct{}
}

func (s *Service) ImportConversation(messages []agent.Message) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(messages) < 3 {
		return "", fmt.Errorf("no conversation to import")
	}
	now := time.Now().UTC()
	task := &Task{ID: newID("task_"), UpdatedAt: now, Jobs: []string{}}
	for i := 1; i+1 < len(messages); i++ {
		if messages[i].Role != "user" || messages[i+1].Role != "assistant" {
			continue
		}
		if task.Title == "" {
			task.Title = messages[i].Content
		}
		answer := messages[i+1].Content
		job := &Job{TaskID: task.ID, JobID: newID("job_"), Status: "succeeded", Answer: &answer, UserText: messages[i].Content, CreatedAt: now}
		s.state.Jobs[job.JobID] = job
		task.Jobs = append(task.Jobs, job.JobID)
		i++
	}
	if len(task.Jobs) == 0 {
		return "", fmt.Errorf("no completed turns to import")
	}
	s.state.Tasks[task.ID] = task
	if err := s.save(); err != nil {
		delete(s.state.Tasks, task.ID)
		for _, id := range task.Jobs {
			delete(s.state.Jobs, id)
		}
		return "", err
	}
	return task.ID, nil
}

func New(path, token string, engine Engine) (*Service, error) {
	return NewWithRecorder(path, token, engine, nil)
}

func NewWithRecorder(path, token string, engine Engine, recorder *observability.Recorder) (*Service, error) {
	if path == "" || token == "" || engine == nil {
		return nil, fmt.Errorf("state path, token and engine are required")
	}
	s := &Service{recorder: recorder, path: path, token: token, engine: engine, notify: make(chan struct{}), work: make(chan struct{}, 1)}
	s.state = state{Jobs: map[string]*Job{}, Tasks: map[string]*Task{}, Requests: map[string]string{}, Queue: []string{}}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &s.state); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if s.state.Jobs == nil || s.state.Tasks == nil || s.state.Requests == nil {
		return nil, fmt.Errorf("invalid task state")
	}
	if s.state.TraceParents == nil {
		s.state.TraceParents = make(map[string]string)
	}
	for _, job := range s.state.Jobs {
		if job.Status == "running" {
			job.Status = "failed"
			job.Error = &Failure{"job_interrupted", "Сервис был перезапущен во время обработки."}
		}
	}
	if err := s.save(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) save() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), "tasks-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), s.path)
}

func newID(prefix string) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:])
}
func (s *Service) signal() {
	close(s.notify)
	s.notify = make(chan struct{})
	select {
	case s.work <- struct{}{}:
	default:
	}
}

func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	if len(s.state.Queue) > 0 {
		select {
		case s.work <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.work:
		}
		for {
			s.mu.Lock()
			if len(s.state.Queue) == 0 {
				s.mu.Unlock()
				break
			}
			id := s.state.Queue[0]
			job := s.state.Jobs[id]
			if job == nil || job.Status != "queued" {
				s.state.Queue = s.state.Queue[1:]
				_ = s.save()
				s.mu.Unlock()
				continue
			}
			job.Status = "running"
			if err := s.save(); err != nil {
				job.Status = "queued"
				s.mu.Unlock()
				time.Sleep(time.Second)
				s.signalWork()
				break
			}
			messages := []agent.Message{{Role: "system", Content: "Ты персональный ассистент. Отвечай на языке пользователя. Не утверждай, что выполнил действие, которого не выполнял."}}
			for _, jid := range s.state.Tasks[job.TaskID].Jobs {
				previous := s.state.Jobs[jid]
				if previous == nil {
					continue
				}
				messages = append(messages, agent.Message{Role: "user", Content: previous.UserText})
				if jid != id && previous.Status == "succeeded" && previous.Answer != nil {
					messages = append(messages, agent.Message{Role: "assistant", Content: *previous.Answer})
				}
			}
			parent := s.state.TraceParents[id]
			s.signal()
			s.mu.Unlock()
			turnCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			turnCtx = (propagation.TraceContext{}).Extract(turnCtx, propagation.MapCarrier{"traceparent": parent})
			turnCtx = observability.WithCorrelation(turnCtx, observability.Correlation{TaskID: job.TaskID, JobID: job.JobID})
			turnCtx, finish := s.recorder.Start(turnCtx, observability.JobRun)
			answer, runErr := s.engine(context.WithValue(turnCtx, taskIDKey{}, job.TaskID), messages)
			result := observability.Result{Code: observability.ContextError(runErr)}
			if result.Code == "" && (runErr != nil || strings.TrimSpace(answer) == "") {
				result.Code = observability.TurnFailed
			}
			finish(result)
			cancel()
			s.mu.Lock()
			job = s.state.Jobs[id]
			if runErr != nil || strings.TrimSpace(answer) == "" {
				job.Status = "failed"
				job.Error = &Failure{"model_unavailable", "Не удалось получить ответ модели."}
			} else {
				job.Status = "succeeded"
				job.Answer = &answer
			}
			s.state.Queue = s.state.Queue[1:]
			s.state.Tasks[job.TaskID].UpdatedAt = time.Now().UTC()
			if err := s.save(); err != nil {
				s.mu.Unlock()
				return
			}
			s.signal()
			s.mu.Unlock()
		}
	}
}
func (s *Service) signalWork() {
	select {
	case s.work <- struct{}{}:
	default:
	}
}

func jsonResponse(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func fail(w http.ResponseWriter, status int, code, message string) {
	if status == 401 {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	jsonResponse(w, status, map[string]any{"error": Failure{code, message}})
}

func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.token)) != 1 {
		fail(w, 401, "unauthorized", "Недействительный токен.")
		return
	}
	switch {
	case r.Method == "POST" && r.URL.Path == "/v1/jobs":
		s.post(w, r)
	case r.Method == "GET" && r.URL.Path == "/v1/tasks":
		s.list(w)
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v1/tasks/"):
		s.task(w, strings.TrimPrefix(r.URL.Path, "/v1/tasks/"))
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v1/jobs/"):
		id := strings.TrimPrefix(r.URL.Path, "/v1/jobs/")
		if strings.HasSuffix(id, "/events") {
			s.events(w, r, strings.TrimSuffix(id, "/events"))
		} else {
			s.job(w, id)
		}
	default:
		fail(w, 404, "not_found", "Маршрут не найден.")
	}
}

func (s *Service) post(w http.ResponseWriter, r *http.Request) {
	var input struct {
		RequestID string `json:"request_id"`
		TaskID    string `json:"task_id"`
		Text      string `json:"text"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || strings.TrimSpace(input.RequestID) == "" || strings.TrimSpace(input.Text) == "" || len(input.Text) > 65536 {
		fail(w, 400, "invalid_request", "Укажи request_id и текст.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if oldID := s.state.Requests[input.RequestID]; oldID != "" {
		old := s.state.Jobs[oldID]
		if old.UserText != input.Text || old.OriginalTaskID != input.TaskID {
			fail(w, 409, "request_id_conflict", "Идентификатор уже использован для другого запроса.")
			return
		}
		jsonResponse(w, 200, old)
		return
	}
	task := s.state.Tasks[input.TaskID]
	if input.TaskID != "" && task == nil {
		fail(w, 404, "not_found", "Диалог не найден.")
		return
	}
	if task != nil {
		for _, id := range task.Jobs {
			j := s.state.Jobs[id]
			if j.Status == "queued" || j.Status == "running" {
				jsonResponse(w, 409, map[string]any{"error": Failure{"task_busy", "Агент ещё отвечает в этом диалоге."}, "task_id": task.ID, "job_id": id})
				return
			}
		}
	}
	newTask := task == nil
	var previousUpdated time.Time
	if task != nil {
		previousUpdated = task.UpdatedAt
	}
	if task == nil {
		task = &Task{ID: newID("task_"), Title: input.Text, UpdatedAt: time.Now().UTC(), Jobs: []string{}}
		if len(task.Title) > 80 {
			task.Title = string([]rune(task.Title)[:min(80, len([]rune(task.Title)))])
		}
		s.state.Tasks[task.ID] = task
	}
	job := &Job{TaskID: task.ID, JobID: newID("job_"), Status: "queued", UserText: input.Text, RequestID: input.RequestID, OriginalTaskID: input.TaskID, CreatedAt: time.Now().UTC()}
	ctx := observability.WithCorrelation(r.Context(), observability.Correlation{TaskID: job.TaskID, JobID: job.JobID})
	ctx, finish := s.recorder.Start(ctx, observability.JobAccept)
	carrier := propagation.MapCarrier{}
	(propagation.TraceContext{}).Inject(ctx, carrier)
	if parent := carrier.Get("traceparent"); parent != "" {
		s.state.TraceParents[job.JobID] = parent
	}
	s.state.Jobs[job.JobID] = job
	task.Jobs = append(task.Jobs, job.JobID)
	task.UpdatedAt = job.CreatedAt
	s.state.Requests[input.RequestID] = job.JobID
	s.state.Queue = append(s.state.Queue, job.JobID)
	if err := s.save(); err != nil {
		delete(s.state.Jobs, job.JobID)
		delete(s.state.TraceParents, job.JobID)
		finish(observability.Result{Code: observability.JobSubmitFailed})
		delete(s.state.Requests, input.RequestID)
		s.state.Queue = s.state.Queue[:len(s.state.Queue)-1]
		if newTask {
			delete(s.state.Tasks, task.ID)
		} else {
			task.Jobs = task.Jobs[:len(task.Jobs)-1]
			task.UpdatedAt = previousUpdated
		}
		fail(w, 500, "internal_error", "Не удалось сохранить задание.")
		return
	}
	finish(observability.Result{})
	s.signal()
	jsonResponse(w, 202, job)
}

func (s *Service) job(w http.ResponseWriter, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.state.Jobs[id]; j != nil {
		jsonResponse(w, 200, j)
	} else {
		fail(w, 404, "not_found", "Задание не найдено.")
	}
}
func (s *Service) list(w http.ResponseWriter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tasks := make([]*Task, 0, len(s.state.Tasks))
	for _, t := range s.state.Tasks {
		tasks = append(tasks, t)
	}
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i].UpdatedAt.Equal(tasks[j].UpdatedAt) {
			return tasks[i].ID < tasks[j].ID
		}
		return tasks[i].UpdatedAt.After(tasks[j].UpdatedAt)
	})
	if len(tasks) > 20 {
		tasks = tasks[:20]
	}
	jsonResponse(w, 200, map[string]any{"tasks": tasks})
}
func (s *Service) task(w http.ResponseWriter, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.state.Tasks[id]
	if t == nil {
		fail(w, 404, "not_found", "Диалог не найден.")
		return
	}
	turns := make([]*Job, 0, len(t.Jobs))
	active := any(nil)
	for _, jid := range t.Jobs {
		j := s.state.Jobs[jid]
		turns = append(turns, j)
		if j.Status == "queued" || j.Status == "running" {
			active = j.JobID
		}
	}
	jsonResponse(w, 200, map[string]any{"task_id": t.ID, "title": t.Title, "updated_at": t.UpdatedAt, "active_job_id": active, "turns": turns})
}

func (s *Service) events(w http.ResponseWriter, r *http.Request, id string) {
	s.mu.Lock()
	if s.state.Jobs[id] == nil {
		s.mu.Unlock()
		fail(w, 404, "not_found", "Задание не найдено.")
		return
	}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	flusher, ok := w.(http.Flusher)
	if !ok {
		fail(w, 500, "internal_error", "Поток недоступен.")
		return
	}
	write := func(kind string, data any) {
		raw, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, raw)
		flusher.Flush()
	}
	s.mu.Lock()
	j := *s.state.Jobs[id]
	changed := s.notify
	s.mu.Unlock()
	text := ""
	if j.Answer != nil {
		text = *j.Answer
	}
	write("snapshot", map[string]any{"job_id": id, "status": j.Status, "text": text})
	for {
		switch j.Status {
		case "succeeded":
			write("done", map[string]any{"job_id": id, "status": "succeeded"})
			return
		case "failed":
			write("error", map[string]any{"job_id": id, "status": "failed", "error": j.Error})
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		}
		s.mu.Lock()
		j = *s.state.Jobs[id]
		changed = s.notify
		s.mu.Unlock()
		if j.Answer != nil && strings.HasPrefix(*j.Answer, text) && len(*j.Answer) > len(text) {
			write("delta", map[string]any{"text": (*j.Answer)[len(text):]})
			text = *j.Answer
		}
	}
}
