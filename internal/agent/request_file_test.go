package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"gooddy-acp/internal/jsonx"
	"gooddy-acp/internal/prompts"
	"gooddy-acp/internal/tools"
)

// A long request stays a pointer on every round: the tool round is the place
// where the question would otherwise be pasted into the input field again.
func TestLongPromptStaysAPointerInTheToolRound(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "note.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	driver := &fakeDriver{answers: []string{
		"```gooddy-tools\n{\"tool\":\"read\",\"arguments\":{\"path\":\"note.txt\"}}\n```",
		"готово",
	}}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	sessionID := newSessionAt(t, agent, cwd)
	s := agent.findSession(sessionID)
	s.mu.Lock()
	s.grants[grantKey(tools.Call{ID: "read", Arguments: map[string]any{"path": "note.txt"}})] = true
	s.mu.Unlock()
	text := strings.TrimSpace(strings.Repeat("строка длинного запроса\n", 600))

	result, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": sessionID, "prompt": text,
	})
	if err != nil {
		t.Fatal(err)
	}
	if jsonx.String(jsonx.Field(result, "stopReason")) != "end_turn" {
		t.Fatalf("result = %v", result)
	}
	if len(driver.prompts) != 2 {
		t.Fatalf("prompts = %d", len(driver.prompts))
	}
	if driver.prompts[0] != pointerPrompt {
		t.Fatalf("the first prompt is not the pointer: %q", driver.prompts[0])
	}
	followUp := driver.prompts[1]
	if utf8.RuneCountInString(followUp) > 8192 {
		t.Fatalf("the tool round prompt is %d characters", utf8.RuneCountInString(followUp))
	}
	if !strings.Contains(followUp, pointerPrompt) {
		t.Fatalf("the tool round does not point at the file: %q", followUp)
	}
	if strings.Contains(followUp, "строка длинного запроса\nстрока") {
		t.Fatalf("the tool round pasted the whole request: %q", followUp)
	}
	if !strings.Contains(followUp, "hello") {
		t.Fatalf("the tool result is missing from the tool round: %q", followUp)
	}
	for _, round := range driver.attachments {
		if findAttachment(round, "coddy-request.md") == nil {
			t.Fatalf("round attachments = %v", attachmentNames(round))
		}
		if findAttachment(round, "gooddy-request.json") == nil {
			t.Fatalf("round attachments = %v", attachmentNames(round))
		}
	}
}

// The retry after a refusal drops the attachments. A pointer to a file that is
// not there would be a lie, so the text is sent cut to the limit and marked.
func TestLongPromptWithoutAttachmentsIsCutAndMarked(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "note.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	driver := &fakeDriver{answers: []string{
		"```gooddy-tools\n{\"tool\":\"read\",\"arguments\":{\"path\":\"note.txt\"}}\n```",
		"Не удается дать ответ на этот поисковый запрос. Попробуйте спросить что-нибудь другое.",
		"финальный ответ",
	}}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	sessionID := newSessionAt(t, agent, cwd)
	s := agent.findSession(sessionID)
	s.mu.Lock()
	s.grants[grantKey(tools.Call{ID: "read", Arguments: map[string]any{"path": "note.txt"}})] = true
	s.mu.Unlock()
	text := strings.TrimSpace(strings.Repeat("строка длинного запроса\n", 600))

	result, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": sessionID, "prompt": text,
	})
	if err != nil {
		t.Fatal(err)
	}
	if jsonx.String(jsonx.Field(result, "stopReason")) != "end_turn" {
		t.Fatalf("result = %v", result)
	}
	if len(driver.prompts) != 3 {
		t.Fatalf("prompts = %d", len(driver.prompts))
	}
	if len(driver.attachments[2]) != 0 {
		t.Fatalf("the retry still carried attachments: %v", attachmentNames(driver.attachments[2]))
	}
	retry := driver.prompts[2]
	if utf8.RuneCountInString(retry) > 8192 {
		t.Fatalf("the retry prompt is %d characters", utf8.RuneCountInString(retry))
	}
	if !strings.Contains(retry, pointerPromptInline) {
		t.Fatalf("the retry does not say the text is cut: %q", retry)
	}
	if !strings.Contains(retry, "обрезан по лимиту Google AI Mode") {
		t.Fatalf("the retry does not explain the cut: %q", retry)
	}
	if strings.Contains(retry, "coddy-request.md") {
		t.Fatalf("the retry promises a file that was not uploaded: %q", retry)
	}
	if !strings.Contains(retry, "строка длинного запроса") {
		t.Fatalf("the retry lost the request text: %q", retry)
	}
}

func TestSpillHelpers(t *testing.T) {
	if overPromptLimit("короткий", 8192) {
		t.Fatal("a short prompt is not over the limit")
	}
	if !overPromptLimit(strings.Repeat("я", 20), 10) {
		t.Fatal("a 20-character prompt is over a 10-character limit")
	}
	if got := cutRunes("первые\nвторые\nтретьи", 10); got != "первые" {
		t.Fatalf("cutRunes = %q", got)
	}
	if got := cutRunes("без переносов строк", 5); got != "без п" {
		t.Fatalf("cutRunes = %q", got)
	}
	attachment := requestFile("весь текст целиком")
	if attachment.Name != requestFileName || string(attachment.Data) != "весь текст целиком" {
		t.Fatalf("requestFile = %v", attachment.Name)
	}
	if utf8.RuneCountInString(pointerPrompt) > 400 {
		t.Fatalf("the pointer must stay short: %d characters", utf8.RuneCountInString(pointerPrompt))
	}
}

func TestFollowUpResultsInlinePromptFitsAndMarksTheCut(t *testing.T) {
	pending := []tools.CallResult{{Call: tools.Call{ID: "read"}, Text: strings.Repeat("результат чтения ", 300)}}
	retry := followUpResultsInlinePrompt(prompts.Default(), "вопрос", pending, 1200)
	if utf8.RuneCountInString(retry) > 1200 {
		t.Fatalf("the retry prompt is %d characters", utf8.RuneCountInString(retry))
	}
	if !strings.Contains(retry, "вопрос") || !strings.Contains(retry, "- read:") {
		t.Fatalf("the retry lost the question or the results: %q", retry)
	}
	if !strings.Contains(retry, "вложенный файл результатов не прикрепился") {
		t.Fatalf("the retry does not explain the missing attachment: %q", retry)
	}
}
