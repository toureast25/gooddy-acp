// The routes are the two OpenAI-compatible endpoints Coddy needs to treat this
// provider as its summarizer: /v1/models for the model list and window, and
// /v1/chat/completions for one compaction request.
package summarizer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"strings"
	"time"

	"gooddy-acp/internal/jsonx"
)

const (
	contentTypeJSON  = "application/json; charset=utf-8"
	contentTypeEvent = "text/event-stream; charset=utf-8"
	serviceName      = "gooddy-summarizer"
)

// route dispatches one request.
func (s *Server) route(conn net.Conn, request httpRequest) {
	if request.Path != "/health" && !s.authorized(request) {
		writeError(conn, 401, "missing or wrong API key")
		return
	}
	switch request.Path {
	case "/health":
		if request.Method != "GET" {
			writeError(conn, 405, "health answers GET only")
			return
		}
		writeJSON(conn, 200, map[string]any{
			"ok":      true,
			"service": serviceName,
			"model":   ModelID,
			"port":    s.Port(),
		})
	case "/v1/models":
		if request.Method != "GET" {
			writeError(conn, 405, "the model list answers GET only")
			return
		}
		writeJSON(conn, 200, map[string]any{
			"object": "list",
			"data": []any{map[string]any{
				"id":                   ModelID,
				"object":               "model",
				"owned_by":             "gooddy",
				"context_length":       ContextWindow,
				"max_context_tokens":   ContextWindow,
				"max_context_length":   ContextWindow,
				"context_window":       ContextWindow,
				"max_input_tokens":     ContextWindow,
				"supports_tool_calls":  false,
				"supports_vision":      false,
				"supports_image_input": false,
			}},
		})
	case "/v1/chat/completions":
		if request.Method != "POST" {
			writeError(conn, 405, "chat completions answer POST only")
			return
		}
		s.handleCompletion(conn, request)
	default:
		writeError(conn, 404, "unknown path "+request.Path)
	}
}

func (s *Server) authorized(request httpRequest) bool {
	token := strings.TrimSpace(s.summarizer.config.Token)
	if token == "" {
		return true
	}
	header := strings.TrimSpace(request.header("authorization"))
	if len(header) < 7 || !strings.EqualFold(header[:7], "bearer ") {
		return false
	}
	return strings.TrimSpace(header[7:]) == token
}

// completionRequest is what Coddy sends for one compaction step.
type completionRequest struct {
	Messages      []Message
	Model         string
	Stream        bool
	IncludeUsage  bool
	PromptTokens  int
	OriginalBytes int
}

func parseCompletion(body []byte) (completionRequest, error) {
	parsed, err := jsonx.Parse(body)
	if err != nil {
		return completionRequest{}, fmt.Errorf("the request body is not JSON: %w", err)
	}
	object, err := jsonx.Object(parsed)
	if err != nil {
		return completionRequest{}, fmt.Errorf("the request body is not a JSON object")
	}
	request := completionRequest{
		Model:         jsonx.String(object["model"]),
		Stream:        jsonx.Bool(object["stream"]),
		IncludeUsage:  jsonx.Bool(jsonx.Field(object["stream_options"], "include_usage")),
		OriginalBytes: len(body),
	}
	items, ok := object["messages"].([]any)
	if !ok || len(items) == 0 {
		return completionRequest{}, fmt.Errorf("the request carries no messages")
	}
	for _, item := range items {
		entry, err := jsonx.Object(item)
		if err != nil {
			continue
		}
		request.Messages = append(request.Messages, Message{
			Role:    jsonx.String(entry["role"]),
			Content: messageText(entry["content"]),
		})
	}
	if len(request.Messages) == 0 {
		return completionRequest{}, fmt.Errorf("the request carries no message text")
	}
	document := Document(request.Messages)
	request.PromptTokens = estimateTokens(document)
	return request, nil
}

// messageText reads a message body: a plain string or the array of parts some
// clients send.
func messageText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	items, ok := value.([]any)
	if !ok {
		return ""
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		entry, err := jsonx.Object(item)
		if err != nil {
			continue
		}
		if text := jsonx.String(entry["text"]); strings.TrimSpace(text) != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// estimateTokens is the rough measure the provider uses elsewhere: two
// characters per token. It only fills the usage block.
func estimateTokens(text string) int {
	return (len(text) + 1) / 2
}

// handleCompletion answers one compaction request: plain JSON or a stream, as
// the client asked.
func (s *Server) handleCompletion(conn net.Conn, request httpRequest) {
	completion, err := parseCompletion(request.Body)
	if err != nil {
		s.summarizer.logf("chat/completions refused: %v", err)
		writeError(conn, 400, err.Error())
		return
	}
	s.summarizer.logf("chat/completions messages=%d chars=%d model=%q stream=%t",
		len(completion.Messages), len(Document(completion.Messages)), completion.Model, completion.Stream)
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), s.summarizer.config.Timeout+10*time.Second)
	defer cancel()
	summary, err := s.summarizer.Summarize(ctx, completion.Messages)
	if err != nil {
		s.summarizer.logf("chat/completions failed after %s: %v", time.Since(started).Round(time.Millisecond), err)
		writeError(conn, 502, err.Error())
		return
	}
	s.summarizer.logf("chat/completions answered chars=%d in %s", len(summary), time.Since(started).Round(time.Millisecond))
	if completion.Stream {
		s.streamCompletion(conn, completion, summary)
		return
	}
	writeJSON(conn, 200, completionPayload(completion, summary))
}

func completionID() string {
	buffer := make([]byte, 8)
	if _, err := rand.Read(buffer); err != nil {
		return fmt.Sprintf("chatcmpl-gooddy-%d", time.Now().UnixNano())
	}
	return "chatcmpl-gooddy-" + hex.EncodeToString(buffer)
}

func usagePayload(prompt string, summary string) map[string]any {
	promptTokens := estimateTokens(prompt)
	completionTokens := estimateTokens(summary)
	return map[string]any{
		"prompt_tokens":     promptTokens,
		"completion_tokens": completionTokens,
		"total_tokens":      promptTokens + completionTokens,
	}
}

func completionPayload(completion completionRequest, summary string) map[string]any {
	return map[string]any{
		"id":      completionID(),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   ModelID,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       map[string]any{"role": "assistant", "content": summary},
			"finish_reason": "stop",
		}},
		"usage": usagePayload(Document(completion.Messages), summary),
	}
}

// streamCompletion writes the summary as a chat.completion.chunk stream. The
// answer is already complete when it is written here: the deltas let a client
// that expects a stream read the same text without special-casing this provider.
func (s *Server) streamCompletion(conn net.Conn, completion completionRequest, summary string) {
	if err := writeStream(conn, contentTypeEvent); err != nil {
		return
	}
	id := completionID()
	created := time.Now().Unix()
	writeEvent := func(payload map[string]any) {
		encoded, err := jsonx.Encode(payload)
		if err != nil {
			return
		}
		_, _ = conn.Write([]byte("data: "))
		_, _ = conn.Write(encoded)
		_, _ = conn.Write([]byte("\n\n"))
	}
	chunk := func(delta map[string]any, finish any) map[string]any {
		return map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   ModelID,
			"choices": []any{map[string]any{
				"index":         0,
				"delta":         delta,
				"finish_reason": finish,
			}},
		}
	}
	writeEvent(chunk(map[string]any{"role": "assistant"}, nil))
	writeEvent(chunk(map[string]any{"content": summary}, nil))
	writeEvent(chunk(map[string]any{}, "stop"))
	if completion.IncludeUsage {
		usage := usagePayload(Document(completion.Messages), summary)
		writeEvent(map[string]any{
			"id":      id,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   ModelID,
			"choices": []any{},
			"usage":   usage,
		})
	}
	_, _ = conn.Write([]byte("data: [DONE]\n\n"))
}

func writeJSON(conn net.Conn, status int, value any) {
	encoded, err := jsonx.Encode(value)
	if err != nil {
		writeError(conn, 500, "cannot encode the response")
		return
	}
	writeBody(conn, status, contentTypeJSON, encoded)
}

func writeError(conn net.Conn, status int, message string) {
	encoded, err := jsonx.Encode(map[string]any{
		"error": map[string]any{
			"message": message,
			"type":    "gooddy_summarizer_error",
		},
	})
	if err != nil {
		writeBody(conn, status, contentTypeJSON, []byte(`{"error":{"message":"internal error"}}`))
		return
	}
	writeBody(conn, status, contentTypeJSON, encoded)
}
