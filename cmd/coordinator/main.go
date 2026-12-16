package main

import (
	"encoding/json"
	"flag"
	"log"
	"os"
	"time"

	"go-llm-cluster/internal/dispatch"

	"trpc.group/trpc-go/trpc-a2a-go/protocol"
)

func main() {
	timeout := flag.Duration("timeout", 30*time.Second, "per-worker timeout")
	flag.Parse()
	var request struct{ Subtasks []dispatch.Subtask }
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
	dispatcher := dispatch.NewDispatcher(*timeout)
	pending := make([]<-chan dispatch.Outcome, len(request.Subtasks))
	for i, input := range request.Subtasks {
		done := make(chan dispatch.Outcome, 1)
		pending[i] = done
		go func() { done <- dispatcher.Dispatch(input) }()
	}
	response := struct {
		Results []dispatch.Outcome `json:"results"`
	}{Results: make([]dispatch.Outcome, len(pending))}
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
