package dispatch

import (
	"context"
	"fmt"
	"time"

	"go-llm-cluster/internal/job"
	"trpc.group/trpc-go/trpc-a2a-go/protocol"
)

type Dispatcher struct {
	timeout time.Duration
}

func NewDispatcher(timeout time.Duration) *Dispatcher {
	return &Dispatcher{timeout: timeout}
}

type Subtask struct {
	Source   job.Source        `json:"source"`
	Worker   string            `json:"worker"`
	URL      string            `json:"url"`
	Prompt   string            `json:"prompt"`
	Root     string            `json:"root"`
	Files    []string          `json:"files"`
	Metadata map[string]string `json:"metadata"`
}

type Outcome struct {
	Worker    string    `json:"worker"`
	MessageID string    `json:"message_id"`
	TaskID    string    `json:"task_id,omitempty"`
	Started   time.Time `json:"started"`
	Finished  time.Time `json:"finished"`
	Status    string    `json:"status"`
	Text      string    `json:"text,omitempty"`
	Error     string    `json:"error,omitempty"`
}

func (d *Dispatcher) Dispatch(input Subtask) (result Outcome) {
	ctx, cancel := context.WithTimeout(context.Background(), d.timeout)
	defer cancel()
	parts, err := job.Parts(ctx, input.Prompt, input.Root, input.Files, input.Metadata, input.Source)
	message := protocol.NewMessage(protocol.MessageRoleUser, parts)
	result = Outcome{Worker: input.Worker, MessageID: message.MessageID, Started: time.Now().UTC(), Status: "error"}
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
