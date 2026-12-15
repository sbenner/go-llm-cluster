package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"time"
)

type topology struct {
	Agents     map[string]agentConfig `json:"agents"`
	MCPServers map[string]string      `json:"mcp_servers"`
}

type agentConfig struct {
	Listen       string   `json:"listen"`
	URL          string   `json:"url"`
	Ollama       string   `json:"ollama"`
	Model        string   `json:"model"`
	MCPServer    string   `json:"mcp_server"`
	DelegateTo   string   `json:"delegate_to"`
	Workers      []string `json:"workers"`
	WriteTimeout string   `json:"write_timeout"`
}

func loadTopology(path, id string) (agentConfig, []workerEndpoint, string, time.Duration, error) {
	var config topology
	file, err := os.Open(path)
	if err != nil {
		return agentConfig{}, nil, "", 0, err
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return agentConfig{}, nil, "", 0, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return agentConfig{}, nil, "", 0, fmt.Errorf("expected one JSON object in %s", path)
	}
	for name, endpoint := range config.MCPServers {
		if !validEndpoint(endpoint) {
			return agentConfig{}, nil, "", 0, fmt.Errorf("MCP server %q needs an HTTP(S) URL", name)
		}
	}
	for name, agent := range config.Agents {
		if agent.Listen == "" || !validEndpoint(agent.URL) || (agent.Ollama != "" && !validEndpoint(agent.Ollama)) {
			return agentConfig{}, nil, "", 0, fmt.Errorf("agent %q needs a listen address and valid HTTP(S) endpoints", name)
		}
		if agent.MCPServer == "" && agent.Ollama == "" {
			return agentConfig{}, nil, "", 0, fmt.Errorf("agent %q needs an MCP or Ollama backend", name)
		}
		if agent.MCPServer != "" && (config.MCPServers[agent.MCPServer] == "" || agent.Ollama != "") {
			return agentConfig{}, nil, "", 0, fmt.Errorf("agent %q must reference a defined MCP server and select one backend", name)
		}
		if agent.DelegateTo != "" && len(agent.Workers) > 0 {
			return agentConfig{}, nil, "", 0, fmt.Errorf("agent %q must use either delegate_to or workers", name)
		}
		seen := map[string]bool{}
		for _, peer := range agent.workerNames() {
			target, ok := config.Agents[peer]
			if !ok || peer == name || seen[peer] || agent.Ollama == "" || len(target.workerNames()) > 0 {
				return agentConfig{}, nil, "", 0, fmt.Errorf("agent %q needs Ollama and distinct non-delegating workers (invalid worker %q)", name, peer)
			}
			seen[peer] = true
		}
		if _, err := agent.timeout(); err != nil {
			return agentConfig{}, nil, "", 0, fmt.Errorf("agent %q: %w", name, err)
		}
	}
	agent, ok := config.Agents[id]
	if !ok {
		return agentConfig{}, nil, "", 0, fmt.Errorf("agent %q is missing from %s", id, path)
	}
	timeout, err := agent.timeout()
	var peers []workerEndpoint
	for _, name := range agent.workerNames() {
		peers = append(peers, workerEndpoint{name: name, url: config.Agents[name].URL})
	}
	return agent, peers, config.MCPServers[agent.MCPServer], timeout, err
}

func (a agentConfig) timeout() (time.Duration, error) {
	if a.WriteTimeout == "" {
		return time.Minute, nil
	}
	timeout, err := time.ParseDuration(a.WriteTimeout)
	if err != nil || timeout <= 0 {
		return 0, fmt.Errorf("invalid write_timeout %q", a.WriteTimeout)
	}
	return timeout, nil
}

func validEndpoint(value string) bool {
	endpoint, err := url.Parse(value)
	return err == nil && (endpoint.Scheme == "http" || endpoint.Scheme == "https") && endpoint.Hostname() != ""
}

func (a agentConfig) workerNames() []string {
	if a.DelegateTo != "" {
		return []string{a.DelegateTo}
	}
	return a.Workers
}
