package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"go-llm-cluster/internal/job"
	"trpc.group/trpc-go/trpc-a2a-go/protocol"
)

type subtask struct {
	Source   job.Source        `json:"source"`
	Worker   string            `json:"worker"`
	URL      string            `json:"url"`
	Prompt   string            `json:"prompt"`
	Root     string            `json:"root"`
	Files    []string          `json:"files"`
	Metadata map[string]string `json:"metadata"`
}

type outcome struct {
	Worker    string    `json:"worker"`
	MessageID string    `json:"message_id"`
	TaskID    string    `json:"task_id,omitempty"`
	Started   time.Time `json:"started"`
	Finished  time.Time `json:"finished"`
	Status    string    `json:"status"`
	Text      string    `json:"text,omitempty"`
	Error     string    `json:"error,omitempty"`
}

func dispatch(input subtask, timeout time.Duration) (result outcome) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	parts, err := job.Parts(ctx, input.Prompt, input.Root, input.Files, input.Metadata, input.Source)
	message := protocol.NewMessage(protocol.MessageRoleUser, parts)
	result = outcome{Worker: input.Worker, MessageID: message.MessageID, Started: time.Now().UTC(), Status: "error"}
	defer func() { result.Finished = time.Now().UTC() }()
	if err != nil {
		result.Error = err.Error()
		return
	}
	worker, err := job.Client(input.URL)
	if err != nil {
		result.Error = err.Error()
		return
	}
	reply, err := job.Send(ctx, worker, message)
	if err != nil {
		result.Error = err.Error()
		return
	}
	task, ok := reply.Result.(*protocol.Task)
	if !ok {
		result.Error = fmt.Sprintf("expected worker task, got %T", reply.Result)
		return
	}
	result.TaskID = task.ID
	result.Status = string(task.Status.State)
	if task.Status.Message != nil {
		for _, part := range task.Status.Message.Parts {
			if text, ok := part.(*protocol.TextPart); ok {
				result.Text += text.Text
			}
		}
	}
	return
}

func main() {
	timeout := flag.Duration("timeout", 30*time.Second, "per-worker timeout")
	flag.Parse()
	var request struct{ Subtasks []subtask }
	if err := json.NewDecoder(os.Stdin).Decode(&request); err != nil {
		log.Fatal(err)
	}
	if len(request.Subtasks) == 0 || *timeout <= 0 {
		log.Fatal("provide at least one subtask and a positive timeout")
	}
	for _, input := range request.Subtasks {
		if input.Worker == "" || input.URL == "" || input.Prompt == "" {
			log.Fatal("each subtask needs worker, url, and prompt")
		}
	}
	pending := make([]<-chan outcome, len(request.Subtasks))
	for i, input := range request.Subtasks {
		done := make(chan outcome, 1)
		pending[i] = done
		go func() { done <- dispatch(input, *timeout) }()
	}
	response := struct {
		Results []outcome `json:"results"`
	}{Results: make([]outcome, len(pending))}
	failed := false
	for i, done := range pending {
		response.Results[i] = <-done
		failed = failed || response.Results[i].Status != string(protocol.TaskStateCompleted)
	}
	if err := json.NewEncoder(os.Stdout).Encode(response); err != nil {
		log.Fatal(err)
	}
	if failed {
		os.Exit(1)
	}
}
