package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/jsonx"
	"gooddy-acp/internal/tools"
)

func TestPromptExecutesAToolAndFeedsResultsBack(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "note.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	driver := &fakeDriver{answers: []string{
		"```gooddy-tools\n{\"tool\":\"read\",\"arguments\":{\"path\":\"note.txt\"}}\n```",
		"done",
	}}
	agent, capture := newAgent(t, &fakeFactory{driver: driver})
	id := newSessionAt(t, agent, cwd)
	s := agent.findSession(id)
	s.mu.Lock()
	s.grants[grantKey(tools.Call{ID: "read", Arguments: map[string]any{"path": "note.txt"}})] = true
	s.mu.Unlock()

	result, err := agent.Request(context.Background(), "session/prompt", map[string]any{"sessionId": id, "prompt": "read it"})
	if err != nil {
		t.Fatal(err)
	}
	if jsonx.String(jsonx.Field(result, "stopReason")) != "end_turn" {
		t.Fatalf("result = %v", result)
	}
	if len(driver.prompts) != 2 {
		t.Fatalf("prompts = %v", driver.prompts)
	}
	second := findAttachment(driver.attachments[1], "gooddy-request.json")
	if second == nil || !strings.Contains(string(second.Data), "function_call_output") || !strings.Contains(string(second.Data), `"read"`) {
		t.Fatalf("second round attachments = %v", attachmentNames(driver.attachments[1]))
	}
	request := findAttachment(driver.attachments[0], "gooddy-request.json")
	if request == nil || !strings.Contains(string(request.Data), `"tools"`) || !strings.Contains(string(request.Data), `"input"`) {
		t.Fatalf("first round attachments = %v", attachmentNames(driver.attachments[0]))
	}
	results := findAttachment(driver.attachments[1], "gooddy-request.json")
	if results == nil || !strings.Contains(string(results.Data), "hello") || !strings.Contains(string(results.Data), "function_call_output") {
		t.Fatalf("tool results = %v", attachmentNames(driver.attachments[1]))
	}

	var statuses []string
	for _, notification := range capture.notifications(t) {
		update, _ := jsonx.Object(jsonx.Field(notification, "params"))
		if jsonx.String(jsonx.Field(update, "update")) != "" {
			continue
		}
		body, _ := jsonx.Object(update["update"])
		if jsonx.String(body["sessionUpdate"]) == "tool_call_update" {
			statuses = append(statuses, jsonx.String(body["status"]))
		}
	}
	if !contains(statuses, "in_progress") || !contains(statuses, "completed") {
		t.Fatalf("tool statuses = %v", statuses)
	}
}

func TestPromptRefusesADisallowedTool(t *testing.T) {
	driver := &fakeDriver{answers: []string{
		"```gooddy-tools\n{\"tool\":\"run_command\",\"arguments\":{\"command\":\"dir\"}}\n```",
	}}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	id := newSession(t, agent)
	if _, err := agent.Request(context.Background(), "session/set_mode", map[string]any{"sessionId": id, "modeId": "plan"}); err != nil {
		t.Fatal(err)
	}
	result, err := agent.Request(context.Background(), "session/prompt", map[string]any{"sessionId": id, "prompt": "list files"})
	if err != nil {
		t.Fatal(err)
	}
	if jsonx.String(jsonx.Field(result, "stopReason")) != "agent_refused" {
		t.Fatalf("result = %v", result)
	}
	if len(driver.prompts) != 1 {
		t.Fatalf("prompts = %v", driver.prompts)
	}
}

func TestPromptReportsAMissingPermissionClient(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "note.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	driver := &fakeDriver{answers: []string{
		"```gooddy-tools\n{\"tool\":\"read\",\"arguments\":{\"path\":\"note.txt\"}}\n```",
		"done",
	}}
	agent := New(Config{Home: t.TempDir(), Version: "test", MaxPromptChars: 8192, IdleClose: time.Minute}, &fakeFactory{driver: driver})
	id := newSessionAt(t, agent, cwd)
	result, err := agent.Request(context.Background(), "session/prompt", map[string]any{"sessionId": id, "prompt": "read it"})
	if err != nil {
		t.Fatal(err)
	}
	if jsonx.String(jsonx.Field(result, "stopReason")) != "end_turn" {
		t.Fatalf("result = %v", result)
	}
	results := findAttachment(driver.attachments[1], "gooddy-request.json")
	if results == nil || !strings.Contains(string(results.Data), "permission request failed") {
		t.Fatalf("tool results = %v", attachmentNames(driver.attachments[1]))
	}
}

func TestPromptAddsAttachmentsToTheFirstRound(t *testing.T) {
	driver := &fakeDriver{answer: "ok"}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	id := newSession(t, agent)
	prompt := []any{
		map[string]any{"type": "text", "text": "look"},
		map[string]any{"type": "image", "mimeType": "image/png", "data": "aGVsbG8=", "name": "shot.png"},
	}
	if _, err := agent.Request(context.Background(), "session/prompt", map[string]any{"sessionId": id, "prompt": prompt}); err != nil {
		t.Fatal(err)
	}
	names := attachmentNames(driver.attachments[0])
	if !contains(names, "shot.png") || !contains(names, "gooddy-request.json") {
		t.Fatalf("attachments = %v", names)
	}
}

func attachmentNames(attachments []aimode.Attachment) []string {
	names := make([]string, 0, len(attachments))
	for _, item := range attachments {
		names = append(names, item.Name)
	}
	return names
}

func findAttachment(attachments []aimode.Attachment, name string) *aimode.Attachment {
	for index := range attachments {
		if attachments[index].Name == name {
			return &attachments[index]
		}
	}
	return nil
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
