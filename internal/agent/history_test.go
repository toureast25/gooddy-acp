package agent

import (
	"context"
	"strings"
	"testing"
)

// Cases ported from test/history.test.js: the Go provider must split Coddy's
// compacted transcript exactly like the Node one does.
func coddyHistory(lines ...string) string {
	return strings.Join(append([]string{
		"The conversation so far, which you are continuing. Answer the last user message.",
		"",
		"## User",
		"ghbdtn",
		"",
		"## Assistant",
		"Привет!",
		"",
	}, lines...), "\n")
}

const messageMarker = "## User (the message to answer)"

func TestSplitHistoryPromptSeparatesTheTranscript(t *testing.T) {
	history, message, ok := splitHistoryPrompt(coddyHistory(messageMarker, "на чем мы остановились?"))
	if !ok {
		t.Fatal("the transcript was not split")
	}
	if message != "на чем мы остановились?" {
		t.Fatalf("message = %q", message)
	}
	if !strings.HasPrefix(history, "The conversation so far") || !strings.Contains(history, "## Assistant\nПривет!") {
		t.Fatalf("history = %q", history)
	}
	if strings.Contains(history, "на чем мы остановились?") {
		t.Fatalf("history = %q", history)
	}
}

func TestSplitHistoryPromptKeepsAMultiLineMessage(t *testing.T) {
	_, message, ok := splitHistoryPrompt(coddyHistory(messageMarker, "на чем мы остановились?", "вторая строка"))
	if !ok {
		t.Fatal("the transcript was not split")
	}
	if message != "на чем мы остановились?\nвторая строка" {
		t.Fatalf("message = %q", message)
	}
}

func TestSplitHistoryPromptAcceptsTheRussianMarker(t *testing.T) {
	text := coddyHistory("## Пользователь (сообщение, на которое нужно ответить)", "на чем мы остановились?")
	_, message, ok := splitHistoryPrompt(text)
	if !ok {
		t.Fatal("the Russian marker was not recognised")
	}
	if message != "на чем мы остановились?" {
		t.Fatalf("message = %q", message)
	}
}

func TestSplitHistoryPromptIgnoresAnOrdinaryPrompt(t *testing.T) {
	if _, _, ok := splitHistoryPrompt("на чем мы остановились?"); ok {
		t.Fatal("an ordinary prompt must not be split")
	}
	head := strings.Join(strings.Split(coddyHistory(messageMarker), messageMarker)[:1], messageMarker)
	if _, _, ok := splitHistoryPrompt(head); ok {
		t.Fatal("a transcript without the answer marker must not be split")
	}
	if _, _, ok := splitHistoryPrompt(""); ok {
		t.Fatal("an empty prompt must not be split")
	}
}

func TestSplitHistoryPromptRequiresAMessageAfterTheMarker(t *testing.T) {
	head := strings.Join(strings.Split(coddyHistory(messageMarker), messageMarker)[:1], messageMarker)
	if _, _, ok := splitHistoryPrompt(head + messageMarker + "\n   "); ok {
		t.Fatal("an empty message must not be split")
	}
}

// A compacted transcript longer than the prompt limit reaches Google as a file,
// and the message to answer stays in the input field untouched.
func TestCompactedHistoryArrivesAsAFile(t *testing.T) {
	driver := &fakeDriver{answer: "Готово."}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	sessionID := newSession(t, agent)
	text := strings.Replace(coddyHistory(messageMarker, "на чем мы остановились?"), "ghbdtn", strings.Repeat("x", 9000), 1)
	if runeLen(text) <= 8192 {
		t.Fatalf("the test prompt is only %d characters", runeLen(text))
	}

	if _, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": sessionID, "prompt": text,
	}); err != nil {
		t.Fatal(err)
	}
	if driver.prompts[0] != "на чем мы остановились?" {
		t.Fatalf("prompt = %q", driver.prompts[0])
	}
	history := findAttachment(driver.attachments[0], "coddy-conversation.md")
	if history == nil || !strings.Contains(string(history.Data), "## User\n"+strings.Repeat("x", 100)) {
		t.Fatalf("attachments = %v", attachmentNames(driver.attachments[0]))
	}
	if findAttachment(driver.attachments[0], "coddy-request.md") != nil {
		t.Fatal("the message itself fits the limit and must stay the prompt")
	}
}

func TestCompactedHistoryIsDroppedWhenConfigured(t *testing.T) {
	driver := &fakeDriver{answer: "Готово."}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	agent.config.HistoryMode = "drop"
	sessionID := newSession(t, agent)

	if _, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": sessionID, "prompt": coddyHistory(messageMarker, "на чем мы остановились?"),
	}); err != nil {
		t.Fatal(err)
	}
	if driver.prompts[0] != "на чем мы остановились?" {
		t.Fatalf("prompt = %q", driver.prompts[0])
	}
	if findAttachment(driver.attachments[0], "coddy-conversation.md") != nil {
		t.Fatalf("attachments = %v", attachmentNames(driver.attachments[0]))
	}
}
