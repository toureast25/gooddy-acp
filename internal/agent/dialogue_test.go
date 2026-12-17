package agent

import (
	"context"
	"strings"
	"testing"

	"gooddy-acp/internal/jsonx"
)

// dialogueFactory is a fakeFactory that also opens dialogues, the way the live
// factory does with the gooddy Chrome profile.
type dialogueFactory struct {
	fakeFactory
	opened []string
	signIn bool
}

func (f *dialogueFactory) OpenDialogue(ctx context.Context, threadURL string) (bool, error) {
	f.opened = append(f.opened, threadURL)
	return f.signIn, nil
}

func streamedText(t *testing.T, capture *capture) string {
	t.Helper()
	var streamed strings.Builder
	for _, notification := range capture.notifications(t) {
		params, _ := jsonx.Object(jsonx.Field(notification, "params"))
		update, _ := jsonx.Object(params["update"])
		if jsonx.String(update["sessionUpdate"]) != "agent_message_chunk" {
			continue
		}
		content, _ := jsonx.Object(update["content"])
		streamed.WriteString(jsonx.String(content["text"]))
	}
	return streamed.String()
}

func promptText(t *testing.T, agent *Agent, sessionID, text string) {
	t.Helper()
	if _, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []any{map[string]any{"type": "text", "text": text}},
	}); err != nil {
		t.Fatal(err)
	}
}

// The chat link carries the thread tokens of the gooddy Chrome profile, so the
// command reopens that address in a window the person can look at.
func TestDialogueCommandOpensTheThreadAddress(t *testing.T) {
	thread := "https://www.google.com/search?aep=11&udm=50&q=hi&mtid=abc&mstk=def&csuir=1"
	factory := &dialogueFactory{fakeFactory: fakeFactory{driver: &fakeDriver{answer: "OK", url: thread}}}
	agent, capture := newAgent(t, factory)
	sessionID := newSession(t, agent)

	promptText(t, agent, sessionID, "привет")
	promptText(t, agent, sessionID, "/dialogue")

	if len(factory.opened) != 1 || factory.opened[0] != thread {
		t.Fatalf("opened = %v", factory.opened)
	}
	if text := streamedText(t, capture); !strings.Contains(text, "Диалог открыт") {
		t.Fatalf("streamed = %q", text)
	}
}

func TestDialogueCommandAsksToSignIn(t *testing.T) {
	thread := "https://www.google.com/search?q=hi&mtid=abc&mstk=def"
	factory := &dialogueFactory{fakeFactory: fakeFactory{driver: &fakeDriver{answer: "OK", url: thread}}, signIn: true}
	agent, capture := newAgent(t, factory)
	sessionID := newSession(t, agent)

	promptText(t, agent, sessionID, "привет")
	promptText(t, agent, sessionID, "/dialogue")

	if text := streamedText(t, capture); !strings.Contains(text, "войти") {
		t.Fatalf("streamed = %q", text)
	}
}

// A search URL is not a dialogue address: opening it would run the query again.
func TestDialogueCommandRefusesSearchURL(t *testing.T) {
	search := "https://www.google.com/search?newwindow=1&q=hi&udm=50"
	factory := &dialogueFactory{fakeFactory: fakeFactory{driver: &fakeDriver{answer: "OK", url: search}}}
	agent, capture := newAgent(t, factory)
	sessionID := newSession(t, agent)

	promptText(t, agent, sessionID, "привет")
	promptText(t, agent, sessionID, "/dialogue")

	if len(factory.opened) != 0 {
		t.Fatalf("opened = %v", factory.opened)
	}
	if text := streamedText(t, capture); !strings.Contains(text, "нет адреса диалога") {
		t.Fatalf("streamed = %q", text)
	}
}
