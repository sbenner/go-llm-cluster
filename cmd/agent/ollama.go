package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func ollamaGenerator(baseURL, model string) func(context.Context, string) (string, error) {
	client := &http.Client{Timeout: 5 * time.Minute}
	return func(ctx context.Context, prompt string) (string, error) {
		body, err := json.Marshal(struct {
			Model  string `json:"model"`
			Prompt string `json:"prompt"`
			Stream bool   `json:"stream"`
		}{Model: model, Prompt: prompt})
		if err != nil {
			return "", err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(baseURL, "/")+"/api/generate", bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("Ollama returned %s", resp.Status)
		}
		var result struct {
			Response string
			Error    string
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			return "", err
		}
		if result.Error != "" {
			return "", fmt.Errorf("Ollama: %s", result.Error)
		}
		return result.Response, nil
	}
}
