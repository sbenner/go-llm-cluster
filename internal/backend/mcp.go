package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type MCPReviewer struct {
	endpoint string
	client   *mcp.Client
}

func NewMCPReviewer(endpoint string) *MCPReviewer {
	return &MCPReviewer{endpoint: endpoint, client: mcp.NewClient(&mcp.Implementation{Name: "go-llm-cluster", Version: "1.0.0"}, nil)}
}
func (m *MCPReviewer) Generate(ctx context.Context, code string) (string, error) {
	session, err := m.client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: m.endpoint}, nil)
	if err != nil {
		return "", fmt.Errorf("connect to MCP: %w", err)
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "local_review_code",
		Arguments: map[string]string{"code": code},
	})
	if err != nil {
		return "", fmt.Errorf("call local_review_code: %w", err)
	}
	if result.IsError {
		var messages []string
		for _, part := range result.Content {
			if text, ok := part.(*mcp.TextContent); ok {
				messages = append(messages, text.Text)
			}
		}
		return "", fmt.Errorf("local_review_code failed: %s", strings.Join(messages, "\n"))
	}
	var output struct {
		Review string `json:"review"`
	}
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(data, &output); err != nil {
		return "", fmt.Errorf("decode MCP review: %w", err)
	}
	if strings.TrimSpace(output.Review) == "" {
		return "", fmt.Errorf("local_review_code returned an empty review")
	}
	return output.Review, nil
}
