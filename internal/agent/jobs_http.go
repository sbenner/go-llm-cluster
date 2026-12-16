package agent

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"go-llm-cluster/internal/job"
	"trpc.group/trpc-go/trpc-a2a-go/protocol"
)

type JobHandler struct {
	queue *jobStore
}

func NewJobHandler(queue *jobStore) *JobHandler {
	return &JobHandler{queue: queue}
}

func (h *JobHandler) Submit(w http.ResponseWriter, r *http.Request) {
	var input jobInput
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
	id, payload, err := input.payload(false)
	if err != nil {
		writeJobError(w, http.StatusBadRequest, err.Error())
		return
	}
	status, ok := h.queue.submit(id, payload)
	if !ok {
		writeJobError(w, http.StatusTooManyRequests, "too many jobs in progress")
		return
	}
	w.Header().Set("Location", "/job-status/"+status.ID)
	writeJobJSON(w, http.StatusAccepted, status)
}

func (h *JobHandler) Status(w http.ResponseWriter, r *http.Request) {
	h.queue.status(w, r)
}

func (h *JobHandler) Result(w http.ResponseWriter, r *http.Request) {
	h.queue.result(w, r)
}

func writeJobError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

type jobInput struct {
	Prompt   string            `json:"prompt" jsonschema:"Review instructions and expected output"`
	Metadata map[string]string `json:"metadata,omitempty" jsonschema:"Project metadata such as name or directory structure"`
	Files    []jobFile         `json:"files,omitempty" jsonschema:"Selected UTF-8 source files included inline"`
}

type jobFile struct {
	Path    string `json:"path" jsonschema:"Project-relative path"`
	Content string `json:"content" jsonschema:"Complete inline file contents"`
}

func (input jobInput) payload(parallelReview bool) (string, []byte, error) {
	if strings.TrimSpace(input.Prompt) == "" || len(input.Files) > job.MaxFiles {
		return "", nil, fmt.Errorf("provide a prompt and at most %d files", job.MaxFiles)
	}
	parts := []protocol.Part{protocol.NewTextPart(input.Prompt)}
	if len(input.Metadata) > 0 {
		metadata, err := json.Marshal(input.Metadata)
		if err != nil {
			return "", nil, err
		}
		parts = append(parts, protocol.NewTextPart("Project metadata: "+string(metadata)))
	}
	for _, file := range input.Files {
		parts = append(parts, protocol.NewFilePartWithBytes(file.Path, "text/plain", base64.StdEncoding.EncodeToString([]byte(file.Content))))
	}
	if _, err := job.Text(parts); err != nil {
		return "", nil, err
	}
	message := protocol.NewMessage(protocol.MessageRoleUser, parts)
	if parallelReview {
		message.Metadata = map[string]any{parallelReviewKey: true}
	}
	payload, err := json.Marshal(struct {
		Version string                     `json:"jsonrpc"`
		ID      string                     `json:"id"`
		Method  string                     `json:"method"`
		Params  protocol.SendMessageParams `json:"params"`
	}{"2.0", message.MessageID, protocol.MethodMessageSend, protocol.SendMessageParams{Message: message}})
	return message.MessageID, payload, err
}
