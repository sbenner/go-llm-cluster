package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sync"
	"time"

	"go-llm-cluster/internal/job"

	"trpc.group/trpc-go/trpc-a2a-go/client"
	"trpc.group/trpc-go/trpc-a2a-go/protocol"
)

type agentStatus struct {
	Agent    string `json:"agent"`
	Active   *int64 `json:"active_jobs"`
	UptimeMS *int64 `json:"uptime_ms"`
}

func (p *TextProcessor) status(w http.ResponseWriter, _ *http.Request) {
	active := p.jobs.Load()
	uptime := time.Since(p.started).Milliseconds()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(agentStatus{Agent: p.id, Active: &active, UptimeMS: &uptime}); err != nil {
		log.Printf("agent=%s writing status: %v", p.id, err)
	}
}

type workerEndpoint struct{ name, url string }
type workerTarget struct {
	name, statusURL string
	client          *client.A2AClient
	assigned        int64
}
type workerPool struct {
	http    *http.Client
	mu      sync.Mutex
	workers []workerTarget
	next    int
}

func newWorkerPool(endpoints []workerEndpoint) (*workerPool, error) {
	pool := &workerPool{http: &http.Client{Timeout: 2 * time.Second}}
	for _, endpoint := range endpoints {
		worker, err := job.Client(endpoint.url)
		if err != nil {
			return nil, err
		}
		parsed, err := url.Parse(endpoint.url)
		if err != nil {
			return nil, err
		}
		statusURL := (&url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: "/status"}).String()
		pool.workers = append(pool.workers, workerTarget{name: endpoint.name, statusURL: statusURL, client: worker})
	}
	return pool, nil
}

func (p *workerPool) probe(ctx context.Context, endpoint string) (agentStatus, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return agentStatus{}, false
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return agentStatus{}, false
	}
	defer resp.Body.Close()
	var status agentStatus
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&status) != nil || status.Active == nil || *status.Active < 0 {
		return agentStatus{}, false
	}
	return status, true
}

func (p *workerPool) send(ctx context.Context, message protocol.Message) (*protocol.MessageResult, error) {
	if len(p.workers) == 1 {
		// A fixed peer needs no load comparison and may be running an older agent.
		worker := &p.workers[0]
		log.Printf("delegation message=%s worker=%s", message.MessageID, worker.name)
		return job.Send(ctx, worker.client, message)
	}
	loads := make([]int64, len(p.workers))
	var probes sync.WaitGroup
	for i := range p.workers {
		probes.Go(func() {
			loads[i] = -1
			if status, ok := p.probe(ctx, p.workers[i].statusURL); ok {
				loads[i] = *status.Active
			}
		})
	}
	probes.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	selected := -1
	var best int64
	for offset := range p.workers {
		i := (p.next + offset) % len(p.workers)
		if loads[i] < 0 {
			continue
		}
		score := max(loads[i], p.workers[i].assigned)
		if selected < 0 || score < best {
			selected, best = i, score
		}
	}
	if selected < 0 {
		p.mu.Unlock()
		return nil, fmt.Errorf("no workers reported a valid load")
	}
	worker := &p.workers[selected]
	worker.assigned++
	p.next = (selected + 1) % len(p.workers)
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		worker.assigned--
		p.mu.Unlock()
	}()
	log.Printf("delegation message=%s worker=%s active_jobs=%d", message.MessageID, worker.name, loads[selected])
	return job.Send(ctx, worker.client, message)
}

func (p *workerPool) status(w http.ResponseWriter, r *http.Request) {
	type workerStatus struct {
		ID        string `json:"worker_id"`
		URL       string `json:"status_url"`
		Reachable bool   `json:"reachable"`
		Active    *int64 `json:"active_jobs"`
		UptimeMS  *int64 `json:"uptime_ms"`
	}
	results := make([]workerStatus, len(p.workers))
	var probes sync.WaitGroup
	for i := range p.workers {
		probes.Go(func() {
			worker := &p.workers[i]
			status := workerStatus{ID: worker.name, URL: worker.statusURL}
			if current, ok := p.probe(r.Context(), worker.statusURL); ok {
				status.Reachable = true
				status.Active = current.Active
				status.UptimeMS = current.UptimeMS
			}
			results[i] = status
		})
	}
	probes.Wait()
	writeJobJSON(w, http.StatusOK, map[string]any{"workers": results})
}
