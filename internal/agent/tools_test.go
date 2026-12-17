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
	"gooddy-acp/internal/prompts"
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
	// The follow-up is self-contained: the original task and the result travel
	// in the prompt, because a dialogue that just answered stops accepting text.
	if !strings.Contains(driver.prompts[1], "read it") || !strings.Contains(driver.prompts[1], "hello") {
		t.Fatalf("second prompt = %q", driver.prompts[1])
	}
	request := findAttachment(driver.attachments[0], "gooddy-request.json")
	if request == nil || !strings.Contains(string(request.Data), `"tools"`) || !strings.Contains(string(request.Data), `"input"`) {
		t.Fatalf("first round attachments = %v", attachmentNames(driver.attachments[0]))
	}
	if !strings.Contains(driver.prompts[1], "gooddy-tools") {
		t.Fatalf("the follow-up does not ask for the next call: %q", driver.prompts[1])
	}
	full := findAttachment(driver.attachments[1], "gooddy-request.json")
	if full == nil || !strings.Contains(string(full.Data), "function_call_output") || !strings.Contains(string(full.Data), "hello") {
		t.Fatalf("the full tool results are missing from the follow-up attachment: %v", attachmentNames(driver.attachments[1]))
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

func TestRefusedToolRoundIsRetriedWithoutAttachments(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "note.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	driver := &fakeDriver{answers: []string{
		"```gooddy-tools\n{\"tool\":\"read\",\"arguments\":{\"path\":\"note.txt\"}}\n```",
		"Не удается дать ответ на этот поисковый запрос. Попробуйте спросить что-нибудь другое.",
		"final answer",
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
	if len(driver.prompts) != 3 {
		t.Fatalf("prompts = %v", driver.prompts)
	}
	if len(driver.attachments[2]) != 0 {
		t.Fatalf("the retry still carried attachments: %v", attachmentNames(driver.attachments[2]))
	}
	var text strings.Builder
	for _, notification := range capture.notifications(t) {
		update, _ := jsonx.Object(jsonx.Field(notification, "params"))
		body, _ := jsonx.Object(update["update"])
		if jsonx.String(body["sessionUpdate"]) == "agent_message_chunk" {
			content, _ := jsonx.Object(body["content"])
			text.WriteString(jsonx.String(content["text"]))
		}
	}
	if !strings.Contains(text.String(), "final answer") {
		t.Fatalf("the retried answer was not streamed: %q", text.String())
	}
	if strings.Contains(text.String(), "не удается дать ответ") {
		t.Fatalf("the refused round leaked into the dialogue: %q", text.String())
	}
}

func TestFollowUpPromptAppendsResultsForAnOlderTemplate(t *testing.T) {
	results := []tools.CallResult{{Call: tools.Call{ID: "read"}, Text: "hello"}}

	rendered := followUpPrompt(prompts.Set{"toolResults": "Old prompt without placeholders"}, "read it", results)
	if !strings.Contains(rendered, "Old prompt without placeholders") ||
		!strings.Contains(rendered, "read it") ||
		!strings.Contains(rendered, "- read: hello") {
		t.Fatalf("old template prompt = %q", rendered)
	}

	current := followUpPrompt(prompts.Set{"toolResults": "Q: {question}\nR: {results}"}, "read it", results)
	if !strings.Contains(current, "Q: read it") || !strings.Contains(current, "R: - read: hello") {
		t.Fatalf("current template prompt = %q", current)
	}
	if strings.Count(current, "- read: hello") != 1 {
		t.Fatalf("results duplicated: %q", current)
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
	// The follow-up carries the failure in the prompt itself, not in a file.
	if !strings.Contains(driver.prompts[1], "permission request failed") {
		t.Fatalf("second prompt = %q", driver.prompts[1])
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
