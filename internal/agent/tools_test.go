package agent

import (
	"bytes"
	"context"
	"encoding/base64"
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

// The first repeat keeps the files: the composer, not the payload, was the
// problem, and a dropped image makes Google answer about a picture it cannot
// see.
func TestSubmissionRetryKeepsTheAttachments(t *testing.T) {
	driver := &fakeDriver{
		answers:     []string{"answer with the image"},
		onChunk:     []string{"answer with the image"},
		submitFails: 1,
	}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	id := newSession(t, agent)
	image := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n\x00\x00"))

	if _, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": id,
		"prompt": []any{
			map[string]any{"type": "text", "text": "что на скриншоте"},
			map[string]any{"type": "image", "data": image, "mimeType": "image/png"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if len(driver.attachments) != 2 {
		t.Fatalf("attempts = %d, want 2", len(driver.attachments))
	}
	first := driver.attachments[0]
	imageKept := false
	for _, attachment := range first {
		if strings.HasSuffix(attachment.Name, ".png") {
			imageKept = true
		}
	}
	if !imageKept {
		t.Fatalf("the first attempt carried no image: %v", names(first))
	}
	for attempt, attachments := range driver.attachments {
		if len(attachments) != len(first) {
			t.Fatalf("attempt %d carried %d attachments, want %d", attempt, len(attachments), len(first))
		}
		for index, attachment := range attachments {
			if attachment.Name != first[index].Name || len(attachment.Data) != len(first[index].Data) {
				t.Fatalf("attempt %d lost %q: %v", attempt, first[index].Name, names(attachments))
			}
		}
	}
}

// names is the attachment list as it reads in a failure message.
func names(attachments []aimode.Attachment) []string {
	out := make([]string, 0, len(attachments))
	for _, attachment := range attachments {
		out = append(out, attachment.Name)
	}
	return out
}

// Coddy names uploaded screenshots in a <coddy_session_assets> text block with
// absolute paths outside the workspace. Those files must become attachments
// instead of a dead path in the prompt.
func TestSessionAssetsBecomeAttachments(t *testing.T) {
	driver := &fakeDriver{answers: []string{"done"}}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	id := newSession(t, agent)
	assets := filepath.Join(agent.config.Home, "sessions", "sess_example", "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00")
	imagePath := filepath.Join(assets, "pasted-1.png")
	if err := os.WriteFile(imagePath, png, 0o644); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(agent.config.Home, "sessions", "sess_example", "secret.txt")
	if err := os.WriteFile(secret, []byte("must not attach"), 0o644); err != nil {
		t.Fatal(err)
	}

	prompt := "что на скриншоте?\n\n<coddy_session_assets>Uploaded files saved to session assets (read-only). You can read or copy them:\n- " +
		imagePath + "\n- " + secret + "\n</coddy_session_assets>"
	if _, err := agent.Request(context.Background(), "session/prompt", map[string]any{"sessionId": id, "prompt": prompt}); err != nil {
		t.Fatal(err)
	}
	if len(driver.prompts) != 1 {
		t.Fatalf("prompts = %d", len(driver.prompts))
	}
	if strings.Contains(driver.prompts[0], imagePath) {
		t.Fatalf("the prompt still carries the attached image path: %q", driver.prompts[0])
	}
	if !strings.Contains(driver.prompts[0], secret) {
		t.Fatalf("the unreadable path should stay in the prompt: %q", driver.prompts[0])
	}
	found := findAttachment(driver.attachments[0], "pasted-1.png")
	if found == nil || !bytes.Equal(found.Data, png) {
		t.Fatalf("the session screenshot did not arrive: %v", names(driver.attachments[0]))
	}
	for _, attachment := range driver.attachments[0] {
		if attachment.Name == "secret.txt" {
			t.Fatalf("a file outside assets was attached: %v", names(driver.attachments[0]))
		}
	}
}

// Session assets are read-only and tightly scoped: only a file directly under
// <home>/sessions/<id>/assets is accepted, never other session files or paths
// that escape through ".." or a symlink.
func TestLocalAttachmentPathSessionAssetsScope(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	assets := filepath.Join(home, "sessions", "sess_one", "assets")
	nested := filepath.Join(assets, "nested")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(assets, "pasted-1.png")
	secret := filepath.Join(home, "sessions", "sess_one", "secret.txt")
	insideNested := filepath.Join(nested, "pasted-2.png")
	for _, path := range []string{good, secret, insideNested} {
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if resolved, err := localAttachmentPath(good, cwd, home); err != nil || resolved != good {
		t.Fatalf("valid asset = %q, %v", resolved, err)
	}
	for _, path := range []string{secret, insideNested, filepath.Join(assets, "..", "secret.txt")} {
		if _, err := localAttachmentPath(path, cwd, home); err == nil {
			t.Fatalf("path outside assets was accepted: %s", path)
		}
	}
}

// A message with only an image, or only a <coddy_session_assets> path list,
// must still reach Google instead of failing with "Prompt has no text".
func TestAttachmentOnlyPromptGetsAnInstruction(t *testing.T) {
	home := t.TempDir()
	assets := filepath.Join(home, "sessions", "sess_one", "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00")
	path := filepath.Join(assets, "pasted-1.png")
	if err := os.WriteFile(path, png, 0o644); err != nil {
		t.Fatal(err)
	}
	driver := &fakeDriver{answers: []string{"done", "done"}}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	// Force the agent's home to the temp directory holding the asset.
	agent.config.Home = home
	id := newSession(t, agent)

	cases := []any{
		[]any{map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(png), "mimeType": "image/png"}},
		[]any{map[string]any{"type": "text", "text": "<coddy_session_assets>\n- " + path + "\n</coddy_session_assets>"}},
	}
	for index, prompt := range cases {
		if _, err := agent.Request(context.Background(), "session/prompt", map[string]any{"sessionId": id, "prompt": prompt}); err != nil {
			t.Fatalf("case %d: %v", index, err)
		}
		if got := driver.prompts[index]; !strings.Contains(got, attachmentOnlyPrompt) {
			t.Fatalf("case %d prompt = %q", index, got)
		}
		if len(driver.attachments[index]) == 0 {
			t.Fatalf("case %d carried no attachment", index)
		}
	}
}

// Coddy sometimes sends the same screenshot as an ACP image block and as a
// <coddy_session_assets> path; Google must not receive it twice.
func TestParsePromptDeduplicatesSessionAssetImage(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	assets := filepath.Join(home, "sessions", "sess_one", "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00")
	path := filepath.Join(assets, "pasted-1.png")
	if err := os.WriteFile(path, png, 0o644); err != nil {
		t.Fatal(err)
	}
	_, attachments, err := parsePrompt([]any{
		map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(png), "mimeType": "image/png"},
		map[string]any{"type": "text", "text": "<coddy_session_assets>\n- " + path + "\n</coddy_session_assets>"},
	}, cwd, home)
	if err != nil {
		t.Fatal(err)
	}
	if len(attachments) != 1 {
		t.Fatalf("attachments = %v, want one image", names(attachments))
	}
}

// A tool round starts a fresh Google thread, so the user's image must be
// uploaded again instead of vanishing after the first round.
func TestToolRoundKeepsTheImage(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "note.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	driver := &fakeDriver{answers: []string{
		"```gooddy-tools\n{\"tool\":\"read\",\"arguments\":{\"path\":\"note.txt\"}}\n```",
		"done",
	}}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	id := newSessionAt(t, agent, cwd)
	s := agent.findSession(id)
	s.mu.Lock()
	s.grants[grantKey(tools.Call{ID: "read", Arguments: map[string]any{"path": "note.txt"}})] = true
	s.mu.Unlock()
	image := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n\x00\x00"))

	if _, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": id,
		"prompt": []any{
			map[string]any{"type": "text", "text": "read it and look at the picture"},
			map[string]any{"type": "image", "data": image, "mimeType": "image/png"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if len(driver.attachments) != 2 {
		t.Fatalf("rounds = %d, want 2", len(driver.attachments))
	}
	for round, attachments := range driver.attachments {
		found := false
		for _, attachment := range attachments {
			if strings.HasSuffix(attachment.Name, ".png") {
				found = true
			}
		}
		if !found {
			t.Fatalf("round %d lost the image: %v", round, names(attachments))
		}
	}
}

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

// A composer that keeps the query never starts a turn, and only a fresh page
// clears that state. The round is repeated once there, so the person gets an
// answer instead of an error and a stuck tab.
func TestSubmissionFailureIsRetriedInAFreshPage(t *testing.T) {
	driver := &fakeDriver{
		answers:     []string{"answer from the fresh page"},
		onChunk:     []string{"answer from the fresh page"},
		submitFails: 1,
	}
	agent, capture := newAgent(t, &fakeFactory{driver: driver})
	id := newSession(t, agent)

	result, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": id,
		"prompt":    []any{map[string]any{"type": "text", "text": "hello"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if jsonx.String(jsonx.Field(result, "stopReason")) != "end_turn" {
		t.Fatalf("result = %v", result)
	}
	if len(driver.prompts) != 2 {
		t.Fatalf("prompts = %d, want 2: %v", len(driver.prompts), driver.prompts)
	}
	if driver.resets != 1 {
		t.Fatalf("resets = %d, want 1", driver.resets)
	}
	var text strings.Builder
	for _, notification := range capture.notifications(t) {
		update, _ := jsonx.Object(jsonx.Field(notification, "params"))
		body, _ := jsonx.Object(update["update"])
		if jsonx.String(body["sessionUpdate"]) != "agent_message_chunk" {
			continue
		}
		content, _ := jsonx.Object(body["content"])
		text.WriteString(jsonx.String(content["text"]))
	}
	if strings.Count(text.String(), "answer from the fresh page") != 1 {
		t.Fatalf("the retried answer was not streamed once: %q", text.String())
	}
	if strings.Contains(text.String(), "did not accept") {
		t.Fatalf("the submission failure leaked into the chat: %q", text.String())
	}
}

// The retry is bounded: a composer that stays stuck must not cost the turn more
// than two extra rounds, and the reason still reaches the chat as text.
func TestSubmissionFailureGivesUpAfterTwoRetries(t *testing.T) {
	driver := &fakeDriver{submitFails: 5}
	agent, capture := newAgent(t, &fakeFactory{driver: driver})
	id := newSession(t, agent)

	result, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": id,
		"prompt":    []any{map[string]any{"type": "text", "text": "hello"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if jsonx.String(jsonx.Field(result, "stopReason")) != "end_turn" {
		t.Fatalf("result = %v", result)
	}
	if len(driver.prompts) != 3 {
		t.Fatalf("prompts = %d, want 3: %v", len(driver.prompts), driver.prompts)
	}
	if driver.resets != 2 {
		t.Fatalf("resets = %d, want 2", driver.resets)
	}
	var text strings.Builder
	for _, notification := range capture.notifications(t) {
		update, _ := jsonx.Object(jsonx.Field(notification, "params"))
		body, _ := jsonx.Object(update["update"])
		if jsonx.String(body["sessionUpdate"]) != "agent_message_chunk" {
			continue
		}
		content, _ := jsonx.Object(body["content"])
		text.WriteString(jsonx.String(content["text"]))
	}
	if !strings.Contains(text.String(), "did not accept the programmatic submission") {
		t.Fatalf("the failure was not reported: %q", text.String())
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
