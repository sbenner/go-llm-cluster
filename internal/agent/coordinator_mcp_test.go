package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCoordinatorMCP(t *testing.T) {
	queue := newJobStore(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"result":{"status":{"state":"completed","message":{"parts":[{"kind":"text","text":"review complete"}]}}}}`))
	}), time.Second)
	server := httptest.NewServer(coordinatorMCP(queue, 2))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 3 {
		t.Fatalf("tools: %v, %v", tools, err)
	}
	call := func(name string, args any) map[string]any {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || result.IsError {
			t.Fatalf("%s: %v, %v", name, result, err)
		}
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var output map[string]any
		if err := json.Unmarshal(data, &output); err != nil {
			t.Fatal(err)
		}
		return output
	}
	accepted := call("submit_code_review", jobInput{Prompt: "Review this", Files: []jobFile{{Path: "main.go", Content: "package main"}}})
	id, ok := accepted["job_id"].(string)
	if !ok || id == "" {
		t.Fatalf("submission: %v", accepted)
	}
	args := jobIDInput{ID: id}
	for {
		status := call("get_job_status", args)
		if status["status"] == "completed" {
			break
		}
		if status["status"] != "in_progress" {
			t.Fatalf("unexpected status: %v", status)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	result := call("get_job_result", args)
	if result["status"] != "completed" || result["result"] == nil {
		t.Fatalf("result: %v", result)
	}
}
