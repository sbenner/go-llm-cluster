package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"
)

const maxRetainedJobs = 128
const maxActiveJobs = 16

type storedJob struct {
	status            string
	started, finished time.Time
	result            json.RawMessage
	failure           string
}

type jobStatus struct {
	ID        string `json:"job_id"`
	Status    string `json:"status"`
	RuntimeMS int64  `json:"runtime_ms"`
}

func (j storedJob) snapshot(id string) jobStatus {
	end := j.finished
	if end.IsZero() {
		end = time.Now()
	}
	return jobStatus{ID: id, Status: j.status, RuntimeMS: end.Sub(j.started).Milliseconds()}
}

type jobStore struct {
	mu      sync.Mutex
	jobs    map[string]storedJob
	active  int
	handler http.Handler
	timeout time.Duration
}

func newJobStore(handler http.Handler, timeout time.Duration) *jobStore {
	return &jobStore{jobs: make(map[string]storedJob), handler: handler, timeout: timeout}
}

func (s *jobStore) submit(id string, payload []byte) (jobStatus, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active >= maxActiveJobs {
		return jobStatus{}, false
	}
	if len(s.jobs) >= maxRetainedJobs {
		var oldest string
		var finished time.Time
		for key, entry := range s.jobs {
			if !entry.finished.IsZero() && (oldest == "" || entry.finished.Before(finished)) {
				oldest, finished = key, entry.finished
			}
		}
		if oldest == "" {
			return jobStatus{}, false
		}
		delete(s.jobs, oldest)
	}
	entry := storedJob{status: "in_progress", started: time.Now()}
	s.jobs[id] = entry
	s.active++
	go s.run(id, payload)
	return entry.snapshot(id), true
}

func (s *jobStore) run(id string, payload []byte) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("job=%s handler panic: %v", id, recovered)
			s.finish(id, "failure", "internal job error", nil)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	s.handler.ServeHTTP(response, req)
	var envelope struct {
		Result json.RawMessage
		Error  struct{ Message string }
	}
	var task struct {
		Status struct{ State string }
	}
	state, failure := "failure", "coordinator returned an invalid A2A response"
	if ctx.Err() != nil {
		failure = ctx.Err().Error()
	} else if response.Code >= 200 && response.Code < 300 && json.Unmarshal(response.Body.Bytes(), &envelope) == nil {
		if envelope.Error.Message != "" {
			failure = envelope.Error.Message
		} else if json.Unmarshal(envelope.Result, &task) == nil {
			if task.Status.State == "completed" {
				state, failure = "completed", ""
			} else {
				failure = "A2A task ended in state " + task.Status.State
			}
		}
	}
	s.finish(id, state, failure, envelope.Result)
}

func (s *jobStore) finish(id, state, failure string, result json.RawMessage) {
	s.mu.Lock()
	entry := s.jobs[id]
	entry.status, entry.failure, entry.finished = state, failure, time.Now()
	entry.result = result
	s.jobs[id] = entry
	s.active--
	s.mu.Unlock()
}

func (s *jobStore) lookup(w http.ResponseWriter, r *http.Request) (string, storedJob, bool) {
	id := r.PathValue("job_id")
	entry, ok := s.get(id)
	if !ok {
		writeJobError(w, http.StatusNotFound, "unknown job")
	}
	return id, entry, ok
}

func (s *jobStore) status(w http.ResponseWriter, r *http.Request) {
	id, entry, ok := s.lookup(w, r)
	if ok {
		writeJobJSON(w, http.StatusOK, entry.snapshot(id))
	}
}

func (s *jobStore) result(w http.ResponseWriter, r *http.Request) {
	id, entry, ok := s.lookup(w, r)
	if !ok {
		return
	}
	code := http.StatusOK
	if entry.status == "in_progress" {
		code = http.StatusAccepted
	}
	writeJobJSON(w, code, struct {
		jobStatus
		Result json.RawMessage `json:"result,omitempty"`
		Error  string          `json:"error,omitempty"`
	}{entry.snapshot(id), entry.result, entry.failure})
}

func writeJobJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (s *jobStore) get(id string) (storedJob, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.jobs[id]
	return entry, ok
}
