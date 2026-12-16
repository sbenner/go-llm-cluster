package agent

import (
	"context"
	"errors"
	"go-llm-cluster/internal/job"
	"log"
	"sync/atomic"
	"time"
	"trpc.group/trpc-go/trpc-a2a-go/protocol"
	"trpc.group/trpc-go/trpc-a2a-go/taskmanager"
)

func NewTextProcessor(id string, delay time.Duration, started time.Time) *TextProcessor {
	return &TextProcessor{id: id, delay: delay, started: started}
}

type TextProcessor struct {
	started  time.Time
	jobs     atomic.Int64
	id       string
	delay    time.Duration
	generate func(context.Context, string) (string, error)
	delegate func(context.Context, string, []protocol.Part) (string, error)
	review   func(context.Context, string, []protocol.Part) (string, error)
}

func (p *TextProcessor) ProcessMessage(ctx context.Context, message protocol.Message,
	options taskmanager.ProcessOptions, handle taskmanager.TaskHandler) (*taskmanager.MessageProcessingResult, error) {
	if options.Streaming {
		return nil, errors.New("streaming is unsupported")
	}
	text, err := job.Text(message.Parts)
	if err != nil {
		return nil, err
	}
	id, err := handle.BuildTask(message.TaskID, message.ContextID)
	if err != nil {
		return nil, err
	}
	p.jobs.Add(1)
	defer p.jobs.Add(-1)
	log.Printf("worker=%s task=%s message=%s outcome=started", p.id, id, message.MessageID)
	if p.delay > 0 {
		timer := time.NewTimer(p.delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			log.Printf("worker=%s task=%s outcome=canceled", p.id, id)
			return nil, ctx.Err()
		}
	}
	var output string
	if parallel, _ := message.Metadata[parallelReviewKey].(bool); parallel && p.review != nil {
		output, err = p.review(ctx, text, message.Parts)
	} else if p.delegate != nil {
		output, err = p.delegate(ctx, text, message.Parts)
	} else {
		output, err = p.generate(ctx, text)
	}
	state := protocol.TaskStateCompleted
	if err != nil {
		state = protocol.TaskStateFailed
		output = err.Error()
	}
	reply := protocol.NewMessage(protocol.MessageRoleAgent, []protocol.Part{protocol.NewTextPart(output)})
	if err := handle.UpdateTaskState(&id, state, &reply); err != nil {
		return nil, err
	}
	task, err := handle.GetTask(&id)
	if err != nil {
		return nil, err
	}
	log.Printf("worker=%s task=%s outcome=%s", p.id, id, state)
	return &taskmanager.MessageProcessingResult{Result: task.Task()}, nil
}
