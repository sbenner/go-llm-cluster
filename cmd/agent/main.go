package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"sync/atomic"
	"time"

	"go-llm-cluster/internal/job"

	"trpc.group/trpc-go/trpc-a2a-go/protocol"
	"trpc.group/trpc-go/trpc-a2a-go/server"
	"trpc.group/trpc-go/trpc-a2a-go/taskmanager"
)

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

func main() {
	started := time.Now()
	addr := flag.String("listen", "localhost:8080", "listen address")
	url := flag.String("url", "", "advertised A2A URL")
	id := flag.String("id", "worker", "worker ID")
	delay := flag.Duration("delay", 0, "artificial delay before processing")
	ollama := flag.String("ollama", "", "Ollama base URL")
	model := flag.String("model", "gpt-oss:20b", "Ollama model")
	mcpURL := flag.String("mcp", "", "MCP Streamable HTTP URL for source code review")
	writeTimeout := flag.Duration("write-timeout", time.Minute, "HTTP response deadline")
	peer := flag.String("peer", "", "A2A worker URL for coordinator mode")
	topologyPath := flag.String("config", "", "shared topology JSON file")
	flag.Parse()
	var workers []workerEndpoint
	if *peer != "" {
		workers = []workerEndpoint{{name: *peer, url: *peer}}
	}
	if *topologyPath != "" {
		flag.Visit(func(option *flag.Flag) {
			if option.Name != "config" && option.Name != "id" {
				log.Fatalf("configure %s in the topology file when using -config", option.Name)
			}
		})
		agent, configuredWorkers, mcpEndpoint, timeout, err := loadTopology(*topologyPath, *id)
		if err != nil {
			log.Fatal(err)
		}
		*addr, *url, *ollama = agent.Listen, agent.URL, agent.Ollama
		workers, *mcpURL, *writeTimeout = configuredWorkers, mcpEndpoint, timeout
		if agent.Model != "" {
			*model = agent.Model
		}
	}
	if len(workers) > 0 && *ollama == "" {
		log.Fatal("-peer or workers requires Ollama for synthesis")
	}
	if *mcpURL == "" && *ollama == "" {
		log.Fatal("configure an MCP or Ollama backend")
	}
	if *mcpURL != "" && *ollama != "" {
		log.Fatal("choose one of -mcp or -ollama")
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds | log.LUTC)
	if *url == "" {
		*url = "http://" + *addr + "/"
	}
	processor := &TextProcessor{id: *id, delay: *delay, started: started}

	agentCard := server.AgentCard{
		Version:            "1.0.0",
		URL:                *url,
		DefaultInputModes:  []string{"text/plain"},
		DefaultOutputModes: []string{"text/plain"},
	}
	if *ollama != "" {
		processor.generate = ollamaGenerator(*ollama, *model)
		agentCard.Name = "Ollama Agent"
		agentCard.Description = "Generates a response using " + *model
		agentCard.Skills = []server.AgentSkill{{ID: "generate", Name: "Generate text", Tags: []string{"text"}}}
	}
	if *mcpURL != "" {
		processor.generate = mcpReviewGenerator(*mcpURL)
		agentCard.Name = "MCP Code Review Agent"
		agentCard.Description = "Reviews source code using the configured MCP server."
		agentCard.Skills = []server.AgentSkill{{ID: "review", Name: "Review source code", Tags: []string{"code-review"}}}
	}
	var pool *workerPool
	if len(workers) > 0 {
		var err error
		pool, err = newWorkerPool(workers)
		if err != nil {
			log.Fatal(err)
		}
		processor.delegate = delegateThenSynthesize(pool, processor.generate)
		processor.review = parallelReviewer(pool, processor.generate)
		agentCard.Name = "Coordinator Agent"
		agentCard.Description = "Delegates an edge-case analysis and synthesizes the final answer."
		agentCard.Skills = []server.AgentSkill{{ID: "coordinate", Name: "Coordinate and synthesize", Tags: []string{"text"}}}
	}
	agentCard.Name += " (" + *id + ")"
	manager, err := taskmanager.NewMemoryTaskManager(processor)
	if err != nil {
		log.Fatal(err)
	}
	srv, err := server.NewA2AServer(agentCard, manager)
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", processor.status)
	a2a := srv.Handler()
	if pool != nil {
		queue := newJobStore(a2a, *writeTimeout)
		mux.Handle("/mcp", http.MaxBytesHandler(coordinatorMCP(queue, len(workers)), 2<<20))
		mux.Handle("POST /jobs", http.MaxBytesHandler(jobsHandler(queue), 2<<20))
		mux.HandleFunc("GET /job-status/{job_id}", queue.status)
		mux.HandleFunc("GET /result/{job_id}", queue.result)
		mux.HandleFunc("GET /workers/status", pool.status)
	}
	mux.Handle("/", http.MaxBytesHandler(a2a, 2<<20))
	httpServer := &http.Server{Addr: *addr, Handler: mux, ReadTimeout: time.Minute, WriteTimeout: *writeTimeout, IdleTimeout: 5 * time.Minute}
	log.Printf("agent=%s listening=%s", *id, *addr)
	log.Fatal(httpServer.ListenAndServe())
}
