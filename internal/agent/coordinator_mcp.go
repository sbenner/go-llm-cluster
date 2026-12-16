package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type jobIDInput struct {
	ID string `json:"job_id" jsonschema:"Job ID returned by submit_code_review"`
}

func coordinatorMCP(queue *jobStore, workerCount int) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "go-llm-cluster-coordinator", Version: "1.0.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name: "submit_code_review", Description: "Submit a code review with inline source files. With at least two files and two workers, splits the review across two workers. Returns a job ID.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, input jobInput) (*mcp.CallToolResult, jobStatus, error) {
		id, payload, err := input.payload(workerCount >= 2 && len(input.Files) >= 2)
		if err != nil {
			return nil, jobStatus{}, err
		}
		status, ok := queue.submit(id, payload)
		if !ok {
			return nil, jobStatus{}, fmt.Errorf("too many jobs in progress")
		}
		return nil, status, nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_job_status", Description: "Get a coordinator job's state and elapsed time in milliseconds.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, input jobIDInput) (*mcp.CallToolResult, jobStatus, error) {
		entry, ok := queue.get(input.ID)
		if !ok {
			return nil, jobStatus{}, fmt.Errorf("unknown job %q", input.ID)
		}
		return nil, entry.snapshot(input.ID), nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "get_job_result", Description: "Get the coordinator's review result or failure details. Poll get_job_status until the job finishes.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, input jobIDInput) (*mcp.CallToolResult, map[string]any, error) {
		entry, ok := queue.get(input.ID)
		if !ok {
			return nil, nil, fmt.Errorf("unknown job %q", input.ID)
		}
		status := entry.snapshot(input.ID)
		output := map[string]any{"job_id": status.ID, "status": status.Status, "runtime_ms": status.RuntimeMS}
		if len(entry.result) > 0 {
			output["result"] = json.RawMessage(entry.result)
		}
		if entry.failure != "" {
			output["error"] = entry.failure
		}
		return nil, output, nil
	})
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
}
