package agent

import (
	"trpc.group/trpc-go/trpc-a2a-go/protocol"
	"trpc.group/trpc-go/trpc-a2a-go/server"
)

type AgentProvider = server.AgentProvider
type AgentCapabilities = server.AgentCapabilities
type Authentication = server.AgentAuthentication
type AgentSkill = server.AgentSkill
type TaskStatus = protocol.TaskStatus
type Artifact = protocol.Artifact
type Part = protocol.Part

type AgentCard struct {
	Name               string            `json:"name"`
	Description        *string           `json:"description,omitempty"`
	URL                string            `json:"url"`
	Provider           *AgentProvider    `json:"provider,omitempty"`
	Version            string            `json:"version"`
	DocumentationURL   *string           `json:"documentationUrl,omitempty"`
	Capabilities       AgentCapabilities `json:"capabilities"`
	Authentication     *Authentication   `json:"authentication,omitempty"`
	DefaultInputModes  []string          `json:"defaultInputModes"`
	DefaultOutputModes []string          `json:"defaultOutputModes"`
	Skills             []AgentSkill      `json:"skills"`
}

// Task represents a unit of work processed by an agent
type Task struct {
	ID        string      `json:"id"`
	SessionID *string     `json:"sessionId,omitempty"`
	Status    TaskStatus  `json:"status"`
	Artifacts []Artifact  `json:"artifacts,omitempty"`
	History   []Message   `json:"history,omitempty"`
	Metadata  interface{} `json:"metadata,omitempty"`
}

// Message represents communication between users and agents
type Message struct {
	Role     string      `json:"role"` // "user" or "agent"
	Parts    []Part      `json:"parts"`
	Metadata interface{} `json:"metadata,omitempty"`
}
