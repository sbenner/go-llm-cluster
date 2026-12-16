package agent

import (
	"context"
	"fmt"
	"log"
	"strings"

	"trpc.group/trpc-go/trpc-a2a-go/protocol"
)

func delegateThenSynthesize(pool *workerPool, synthesize func(context.Context, string) (string, error)) func(context.Context, string, []protocol.Part) (string, error) {
	return func(ctx context.Context, prompt string, parts []protocol.Part) (string, error) {
		assignment := protocol.NewMessage(protocol.MessageRoleUser, append([]protocol.Part{
			protocol.NewTextPart("Identify the most important edge case or correctness risk in the following request. Give one concise sentence."),
		}, parts...))
		result, err := pool.send(ctx, assignment)
		if err != nil {
			return "", fmt.Errorf("delegate to worker: %w", err)
		}
		notes, err := completedFinding(assignment.MessageID, result)
		if err != nil {
			return "", err
		}
		return synthesize(ctx, fmt.Sprintf("Answer the original request concisely. Evaluate and incorporate the worker finding where relevant.\n\nOriginal request:\n%s\n\nWorker finding:\n%s", prompt, notes))
	}
}

func completedFinding(messageID string, result *protocol.MessageResult) (string, error) {
	task, ok := result.Result.(*protocol.Task)
	if !ok {
		return "", fmt.Errorf("expected worker task, got %T", result.Result)
	}
	log.Printf("delegation message=%s task=%s outcome=%s", messageID, task.ID, task.Status.State)
	if task.Status.State != protocol.TaskStateCompleted || task.Status.Message == nil {
		return "", fmt.Errorf("worker task %s ended in state %s without a usable result", task.ID, task.Status.State)
	}
	var notes strings.Builder
	for _, part := range task.Status.Message.Parts {
		if text, ok := part.(*protocol.TextPart); ok {
			notes.WriteString(text.Text)
		}
	}
	if notes.String() == "" {
		return "", fmt.Errorf("worker task %s returned no text", task.ID)
	}
	return notes.String(), nil
}
