package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go-llm-cluster/internal/job"
	"trpc.group/trpc-go/trpc-a2a-go/protocol"
)

func TestParallelReviewUsesDistinctWorkers(t *testing.T) {
	type request struct{ worker, text string }
	entered := make(chan request, 2)
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	makeWorker := func(worker string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var envelope struct {
				ID     string
				Params protocol.SendMessageParams
			}
			if err := json.NewDecoder(r.Body).Decode(&envelope); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			text, err := job.Text(envelope.Params.Message.Parts)
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			entered <- request{worker, text}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			message := protocol.NewMessage(protocol.MessageRoleAgent, []protocol.Part{protocol.NewTextPart("finding from " + worker)})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": envelope.ID, "result": map[string]any{
				"kind": "task", "id": worker + "-task", "contextId": "review", "status": map[string]any{"state": "completed", "message": message},
			}})
		}))
	}
	mac, linux := makeWorker("mac"), makeWorker("linux")
	defer mac.Close()
	defer linux.Close()
	pool, err := newWorkerPool([]workerEndpoint{{"mac", mac.URL}, {"linux", linux.URL}})
	if err != nil {
		t.Fatal(err)
	}
	input := jobInput{Prompt: "Review these files", Files: []jobFile{{"a.go", "const markerA = 1"}, {"b.go", "const markerB = 2"}}}
	_, payload, err := input.payload(true)
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct{ Params protocol.SendMessageParams }
	if err := json.Unmarshal(payload, &envelope); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output := make(chan error, 1)
	review := parallelReviewer(pool, func(_ context.Context, prompt string) (string, error) {
		if !strings.Contains(prompt, "finding from mac") || !strings.Contains(prompt, "finding from linux") {
			t.Error("missing a worker finding in synthesis")
		}
		return "combined report", nil
	})
	go func() {
		report, err := review(ctx, input.Prompt, envelope.Params.Message.Parts)
		if err == nil && report != "combined report" {
			t.Errorf("unexpected report: %q", report)
		}
		output <- err
	}()
	seen := map[string]bool{}
	for range 2 {
		select {
		case entry := <-entered:
			seen[entry.worker] = true
			want, other := "markerA", "markerB"
			if entry.worker == "linux" {
				want, other = other, want
			}
			if !strings.Contains(entry.text, want) || strings.Contains(entry.text, other) {
				t.Errorf("wrong bundle for %s: %s", entry.worker, entry.text)
			}
		case <-ctx.Done():
			t.Fatal("both workers did not receive their bundles before either returned")
		}
	}
	if len(seen) != 2 {
		t.Fatal("review did not reach distinct workers")
	}
	close(release)
	if err := <-output; err != nil {
		t.Fatal(err)
	}
}
