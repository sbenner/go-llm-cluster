package agent

import (
	"log"
	"net/http"
	"time"

	"go-llm-cluster/internal/backend"
	"trpc.group/trpc-go/trpc-a2a-go/server"
	"trpc.group/trpc-go/trpc-a2a-go/taskmanager"
)

type AgentServer struct {
	http *http.Server
	id   string
}

func NewAgentServer(cfg RuntimeConfig, started time.Time) (*AgentServer, error) {
	processor := NewTextProcessor(cfg.id, cfg.delay, started)

	agentCard := server.AgentCard{
		Version:            "1.0.0",
		URL:                cfg.url,
		DefaultInputModes:  []string{"text/plain"},
		DefaultOutputModes: []string{"text/plain"},
	}
	if cfg.ollama != "" {
		processor.generate = backend.NewOllama(cfg.ollama, cfg.model).Generate
		agentCard.Name = "Ollama Agent"
		agentCard.Description = "Generates a response using " + cfg.model
		agentCard.Skills = []server.AgentSkill{{ID: "generate", Name: "Generate text", Tags: []string{"text"}}}
	}
	if cfg.mcpURL != "" {
		processor.generate = backend.NewMCPReviewer(cfg.mcpURL).Generate
		agentCard.Name = "MCP Code Review Agent"
		agentCard.Description = "Reviews source code using the configured MCP server."
		agentCard.Skills = []server.AgentSkill{{ID: "review", Name: "Review source code", Tags: []string{"code-review"}}}
	}
	var pool *workerPool
	if len(cfg.workers) > 0 {
		var err error
		pool, err = newWorkerPool(cfg.workers)
		if err != nil {
			return nil, err
		}
		processor.delegate = delegateThenSynthesize(pool, processor.generate)
		processor.review = parallelReviewer(pool, processor.generate)
		agentCard.Name = "Coordinator Agent"
		agentCard.Description = "Delegates an edge-case analysis and synthesizes the final answer."
		agentCard.Skills = []server.AgentSkill{{ID: "coordinate", Name: "Coordinate and synthesize", Tags: []string{"text"}}}
	}
	agentCard.Name += " (" + cfg.id + ")"
	manager, err := taskmanager.NewMemoryTaskManager(processor)
	if err != nil {
		return nil, err
	}
	srv, err := server.NewA2AServer(agentCard, manager)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", processor.status)
	a2a := srv.Handler()
	if pool != nil {
		queue := newJobStore(a2a, cfg.writeTimeout)
		jobs := NewJobHandler(queue)
		mux.Handle("/mcp", http.MaxBytesHandler(coordinatorMCP(queue, len(cfg.workers)), 2<<20))
		mux.Handle("POST /jobs", http.MaxBytesHandler(http.HandlerFunc(jobs.Submit), 2<<20))
		mux.HandleFunc("GET /job-status/{job_id}", jobs.Status)
		mux.HandleFunc("GET /result/{job_id}", jobs.Result)
		mux.HandleFunc("GET /workers/status", pool.status)
	}
	mux.Handle("/", http.MaxBytesHandler(a2a, 2<<20))
	httpServer := &http.Server{Addr: cfg.listen, Handler: mux, ReadTimeout: time.Minute, WriteTimeout: cfg.writeTimeout, IdleTimeout: 5 * time.Minute}
	return &AgentServer{http: httpServer, id: cfg.id}, nil
}

func (s *AgentServer) ListenAndServe() error {
	log.Printf("agent=%s listening=%s", s.id, s.http.Addr)
	return s.http.ListenAndServe()
}
