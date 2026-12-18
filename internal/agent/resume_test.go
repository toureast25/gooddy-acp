package agent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"gooddy-acp/internal/dialogues"
)

// resumeDriver reports whether the saved thread was reopened, the way the live
// driver does with a real browser tab.
type resumeDriver struct {
	fakeDriver
	mu       sync.Mutex
	resumed  []string
	restored bool
}

func (d *resumeDriver) ResumeThread(threadURL, marker string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.resumed = append(d.resumed, threadURL+"|"+marker)
	return d.restored, nil
}

func (d *resumeDriver) resumedCalls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.resumed...)
}

type resumeFactory struct {
	mu     sync.Mutex
	driver *resumeDriver
}

func (f *resumeFactory) New(ctx context.Context) (Driver, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.driver, nil
}

// A binding saved on disk is what lets a restarted provider continue the same
// Google thread instead of starting a new one.
func TestSavedBindingReopensTheThreadOnRestart(t *testing.T) {
	driver := &resumeDriver{restored: true}
	driver.answer = "OK"
	agent, capture := newAgent(t, &resumeFactory{driver: driver})

	thread := "https://www.google.com/search?q=hi&udm=50&mtid=abc&mstk=def"
	if saved, _, err := dialogues.Save(agent.config.DialoguesPath, "sess_restart", thread, "первый вопрос"); err != nil || !saved {
		t.Fatalf("seed the binding: saved=%t err=%v", saved, err)
	}

	response, err := agent.Request(context.Background(), "session/load", map[string]any{"sessionId": "sess_restart"})
	if err != nil {
		t.Fatal(err)
	}
	agent.Sent("session/new", map[string]any{}, response)
	promptText(t, agent, "sess_restart", "продолжаем")

	calls := driver.resumedCalls()
	if len(calls) != 1 {
		t.Fatalf("resume calls = %v", calls)
	}
	want := dialogues.NormalizeURL(thread) + "|первый вопрос"
	if calls[0] != want {
		t.Fatalf("resume call = %q, want %q", calls[0], want)
	}
	if len(driver.prompts) != 1 {
		t.Fatalf("the question did not reach Google: %v", driver.prompts)
	}
	if text := streamedText(t, capture); strings.Contains(text, "не открылся") {
		t.Fatalf("a restored thread must not be announced as lost: %q", text)
	}
}

// When Google no longer has the thread, the turn continues in a new dialogue and
// says so instead of pretending the history is there.
func TestResumeFailureIsAnnounced(t *testing.T) {
	driver := &resumeDriver{restored: false}
	driver.answer = "OK"
	agent, capture := newAgent(t, &resumeFactory{driver: driver})

	thread := "https://www.google.com/search?q=hi&udm=50&mtid=abc&mstk=def"
	if saved, _, err := dialogues.Save(agent.config.DialoguesPath, "sess_lost", thread, "первый вопрос"); err != nil || !saved {
		t.Fatalf("seed the binding: saved=%t err=%v", saved, err)
	}
	if _, err := agent.Request(context.Background(), "session/load", map[string]any{"sessionId": "sess_lost"}); err != nil {
		t.Fatal(err)
	}
	promptText(t, agent, "sess_lost", "продолжаем")

	if text := streamedText(t, capture); !strings.Contains(text, "не открылся") {
		t.Fatalf("the lost thread was not announced: %q", text)
	}
	if len(driver.prompts) != 1 {
		t.Fatalf("the question did not reach Google: %v", driver.prompts)
	}
}

// The answer of a turn is bound to the session, so a restart can find it again.
func TestAnswerBindsTheSessionToTheThread(t *testing.T) {
	thread := "https://www.google.com/search?q=hi&udm=50&mtid=abc&mstk=def"
	agent, _ := newAgent(t, &fakeFactory{driver: &fakeDriver{answer: "OK", url: thread}})
	sessionID := newSession(t, agent)
	promptText(t, agent, sessionID, "привет")

	entry, ok := dialogues.Load(agent.config.DialoguesPath, sessionID)
	if !ok {
		t.Fatal("the answer did not bind the session to the thread")
	}
	if entry.URL != thread {
		t.Fatalf("bound url = %q, want %q", entry.URL, thread)
	}
}

func TestSessionsCommandListsBindings(t *testing.T) {
	agent, capture := newAgent(t, &fakeFactory{driver: &fakeDriver{answer: "OK"}})
	sessionID := newSession(t, agent)
	first := "https://www.google.com/search?q=one&udm=50&mtid=a&mstk=b"
	second := "https://www.google.com/search?q=two&udm=50&mtid=c&mstk=d"
	for id, thread := range map[string]string{sessionID: first, "sess_other": second} {
		if saved, _, err := dialogues.Save(agent.config.DialoguesPath, id, thread, "вопрос "+id); err != nil || !saved {
			t.Fatalf("seed %s: saved=%t err=%v", id, saved, err)
		}
	}

	promptText(t, agent, sessionID, "/sessions")

	text := streamedText(t, capture)
	for _, want := range []string{first, second, "эта сессия"} {
		if !strings.Contains(text, want) {
			t.Fatalf("/sessions output is missing %q: %q", want, text)
		}
	}
}

func TestSessionsCommandExplainsAnEmptyStore(t *testing.T) {
	agent, capture := newAgent(t, &fakeFactory{driver: &fakeDriver{answer: "OK"}})
	sessionID := newSession(t, agent)

	promptText(t, agent, sessionID, "/sessions")

	if text := streamedText(t, capture); !strings.Contains(text, "Сохранённых привязок нет") {
		t.Fatalf("streamed = %q", text)
	}
}

// A thread that does not reopen must not cost the chat its history: the turns
// already said travel into the new thread as a file, and the person is told so.
func TestLostDialogueCarriesTheHistoryIntoTheNewThread(t *testing.T) {
	driver := &resumeDriver{restored: false}
	driver.answer = "OK"
	driver.url = "https://www.google.com/search?q=hi&udm=50&mtid=abc&mstk=def"
	agent, capture := newAgent(t, &resumeFactory{driver: driver})
	agent.config.IdleClose = 20 * time.Millisecond
	sessionID := newSession(t, agent)

	promptText(t, agent, sessionID, "первый вопрос")

	// The idle close drops the tab, so the next turn takes a fresh one and has
	// to reopen the saved thread.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		agent.mu.Lock()
		s := agent.sessions[sessionID]
		agent.mu.Unlock()
		s.mu.Lock()
		dropped := s.driver == nil
		s.mu.Unlock()
		if dropped {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	promptText(t, agent, sessionID, "второй вопрос")

	text := streamedText(t, capture)
	if !strings.Contains(text, "Прежний диалог") || !strings.Contains(text, "coddy-conversation.md") {
		t.Fatalf("the person is not told that the history travels with the question: %q", text)
	}
	if len(driver.attachments) < 2 {
		t.Fatalf("attachments = %d", len(driver.attachments))
	}
	carried := driver.attachments[len(driver.attachments)-1]
	for _, item := range carried {
		if item.Name != "coddy-conversation.md" {
			continue
		}
		if !strings.Contains(string(item.Data), "первый вопрос") {
			t.Fatalf("the carried history has no previous turn: %q", string(item.Data))
		}
		return
	}
	t.Fatalf("no coddy-conversation.md attachment: %v", carried)
}
