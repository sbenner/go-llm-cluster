package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"

	"go-llm-cluster/internal/job"
	"trpc.group/trpc-go/trpc-a2a-go/protocol"
)

// jobsHandler adapts inline HTTP submissions to the same A2A task lifecycle.
func jobsHandler(queue *jobStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Prompt   string            `json:"prompt"`
			Metadata map[string]string `json:"metadata"`
			Files    []struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			} `json:"files"`
		}
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			if _, ok := err.(*http.MaxBytesError); ok {
				writeJobError(w, http.StatusRequestEntityTooLarge, "request body exceeds 2 MiB")
			} else {
				writeJobError(w, http.StatusBadRequest, err.Error())
			}
			return
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			writeJobError(w, http.StatusBadRequest, "expected one JSON object")
			return
		}
		if input.Prompt == "" || len(input.Files) > job.MaxFiles {
			writeJobError(w, http.StatusBadRequest, "provide a prompt and at most 64 files")
			return
		}
		parts := []protocol.Part{protocol.NewTextPart(input.Prompt)}
		if len(input.Metadata) > 0 {
			metadata, err := json.Marshal(input.Metadata)
			if err != nil {
				writeJobError(w, http.StatusBadRequest, err.Error())
				return
			}
			parts = append(parts, protocol.NewTextPart("Project metadata: "+string(metadata)))
		}
		for _, file := range input.Files {
			parts = append(parts, protocol.NewFilePartWithBytes(file.Path, "text/plain", base64.StdEncoding.EncodeToString([]byte(file.Content))))
		}
		if _, err := job.Text(parts); err != nil {
			writeJobError(w, http.StatusBadRequest, err.Error())
			return
		}
		message := protocol.NewMessage(protocol.MessageRoleUser, parts)
		payload, err := json.Marshal(struct {
			Version string                     `json:"jsonrpc"`
			ID      string                     `json:"id"`
			Method  string                     `json:"method"`
			Params  protocol.SendMessageParams `json:"params"`
		}{"2.0", message.MessageID, protocol.MethodMessageSend, protocol.SendMessageParams{Message: message}})
		if err != nil {
			writeJobError(w, http.StatusInternalServerError, "could not encode job")
			return
		}
		status, ok := queue.submit(message.MessageID, payload)
		if !ok {
			writeJobError(w, http.StatusTooManyRequests, "too many jobs in progress")
			return
		}
		w.Header().Set("Location", "/job-status/"+status.ID)
		writeJobJSON(w, http.StatusAccepted, status)
	}
}

func writeJobError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
