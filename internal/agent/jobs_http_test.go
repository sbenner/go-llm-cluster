package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go-llm-cluster/internal/job"
	"trpc.group/trpc-go/trpc-a2a-go/protocol"
)

func TestJobsHTTP(t *testing.T) {
	forwarded := make(chan struct{}, 1)
	queue := newJobStore(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() { forwarded <- struct{}{} }()
		var envelope struct {
			ID     string
			Method string
			Params protocol.SendMessageParams
		}
		if r.Method != http.MethodPost || r.URL.Path != "/" {
			t.Fatalf("unexpected A2A request: %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Method != protocol.MethodMessageSend || envelope.ID == "" || envelope.ID != envelope.Params.Message.MessageID {
			t.Fatalf("unexpected A2A envelope: %+v", envelope)
		}
		text, err := job.Text(envelope.Params.Message.Parts)
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{"Review this", "example", "src/a.go", "package demo"} {
			if !strings.Contains(text, value) {
				t.Errorf("missing %q in %q", value, text)
			}
		}
		_, _ = w.Write([]byte(`{"result":{"status":{"state":"completed"}}}`))
	}), time.Second)
	endpoint := http.HandlerFunc(NewJobHandler(queue).Submit)
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"prompt":"Review this","metadata":{"project":"example"},"files":[{"path":"src/a.go","content":"package demo"}]}`, http.StatusAccepted},
		{`{"prompt":"Review this","files":[{"path":"../a.go","content":"package demo"}]}`, http.StatusBadRequest},
		{`{"prompt":"Review this","files":[{"path":"src/a.go"}],"root":"/etc"}`, http.StatusBadRequest},
	} {
		response := httptest.NewRecorder()
		endpoint.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(tc.body)))
		if response.Code != tc.status {
			t.Errorf("got %d, want %d: %s", response.Code, tc.status, response.Body.String())
		}
	}
	select {
	case <-forwarded:
	case <-time.After(time.Second):
		t.Fatal("job was not forwarded")
	}
}

func TestJobPollingLifecycle(t *testing.T) {
	for _, state := range []string{"completed", "failed"} {
		t.Run(state, func(t *testing.T) {
			release := make(chan struct{})
			defer func() {
				select {
				case <-release:
				default:
					close(release)
				}
			}()
			queue := newJobStore(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-release:
					_, _ = w.Write([]byte(`{"result":{"status":{"state":"` + state + `"}}}`))
				case <-r.Context().Done():
				}
			}), time.Second)
			mux := http.NewServeMux()
			mux.Handle("POST /jobs", http.HandlerFunc(NewJobHandler(queue).Submit))
			mux.HandleFunc("GET /job-status/{job_id}", queue.status)
			mux.HandleFunc("GET /result/{job_id}", queue.result)
			submission := httptest.NewRecorder()
			mux.ServeHTTP(submission, httptest.NewRequest(http.MethodPost, "/jobs", strings.NewReader(`{"prompt":"review"}`)))
			var accepted jobStatus
			if err := json.Unmarshal(submission.Body.Bytes(), &accepted); err != nil || submission.Code != http.StatusAccepted || accepted.Status != "in_progress" || accepted.ID == "" {
				t.Fatalf("unexpected submission: %d %s", submission.Code, submission.Body.String())
			}
			get := func(path string) *httptest.ResponseRecorder {
				response := httptest.NewRecorder()
				mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
				return response
			}
			if pending := get("/result/" + accepted.ID); pending.Code != http.StatusAccepted {
				t.Fatalf("pending result: %d %s", pending.Code, pending.Body.String())
			}
			close(release)
			want := "completed"
			if state == "failed" {
				want = "failure"
			}
			deadline := time.Now().Add(time.Second)
			for {
				status := get("/job-status/" + accepted.ID)
				var current jobStatus
				if err := json.Unmarshal(status.Body.Bytes(), &current); err != nil {
					t.Fatal(err)
				}
				if current.Status == want {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("job did not reach %s: %s", want, status.Body.String())
				}
				time.Sleep(time.Millisecond)
			}
			final := get("/result/" + accepted.ID)
			if final.Code != http.StatusOK || !strings.Contains(final.Body.String(), `"result":`) {
				t.Fatalf("unexpected result: %d %s", final.Code, final.Body.String())
			}
			if unknown := get("/job-status/unknown"); unknown.Code != http.StatusNotFound {
				t.Fatalf("unknown job: %d", unknown.Code)
			}
		})
	}
}
