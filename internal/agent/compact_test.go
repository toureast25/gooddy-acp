package agent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/dialogues"
)

// scriptDriver answers with a prepared list of answers and thread addresses, so
// one test can walk a whole compaction: the summary, then the continuation in
// the new thread.
type scriptDriver struct {
	mu          sync.Mutex
	prompts     []string
	attachments [][]aimode.Attachment
	answers     []string
	urls        []string
	closed      bool
}

func (d *scriptDriver) Prompt(ctx context.Context, prompt string, attachments []aimode.Attachment, onChunk func(string)) (aimode.Result, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.prompts = append(d.prompts, prompt)
	d.attachments = append(d.attachments, attachments)
	answer, url := "", ""
	if len(d.answers) > 0 {
		answer, d.answers = d.answers[0], d.answers[1:]
	}
	if len(d.urls) > 0 {
		url, d.urls = d.urls[0], d.urls[1:]
	}
	return aimode.Result{Answer: answer, Complete: true, URL: url}, nil
}

func (d *scriptDriver) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	return nil
}

func (d *scriptDriver) promptAt(index int) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if index >= len(d.prompts) {
		return ""
	}
	return d.prompts[index]
}

func (d *scriptDriver) attachmentAt(index int, name string) *aimode.Attachment {
	d.mu.Lock()
	defer d.mu.Unlock()
	if index >= len(d.attachments) {
		return nil
	}
	return findAttachment(d.attachments[index], name)
}

type scriptFactory struct {
	mu      sync.Mutex
	driver  *scriptDriver
	created int
}

func (f *scriptFactory) New(ctx context.Context) (Driver, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created++
	return f.driver, nil
}

func (f *scriptFactory) driverCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.created
}

// Coddy compacts the chat and sends the transcript as the first prompt of a
// fresh ACP session. The answer must continue the compacted context in a new
// Google thread, and the binding of the thread the chat abandoned must be gone.
func TestCompactionHandoffContinuesInANewGoogleThread(t *testing.T) {
	cwd := t.TempDir()
	oldThread := "https://www.google.com/search?q=old&udm=50&mtid=aaa&mstk=bbb"
	newThread := "https://www.google.com/search?q=new&udm=50&mtid=ccc&mstk=ddd"
	driver := &fakeDriver{answer: "продолжаю", url: newThread}
	agent, capture := newAgent(t, &fakeFactory{driver: driver})
	agent.config.HandoffNewThread = true

	if saved, conflict, err := dialogues.SaveBinding(agent.config.DialoguesPath, dialogues.Entry{
		SessionID: "sess_old", URL: oldThread, Title: "ghbdtn", Cwd: cwd, ChatStart: "ghbdtn",
	}); err != nil || !saved {
		t.Fatalf("seed the old binding: saved=%t conflict=%q err=%v", saved, conflict, err)
	}

	sessionID := newSessionAt(t, agent, cwd)
	promptText(t, agent, sessionID, coddyHistory(messageMarker, "на чем мы остановились?"))

	if len(driver.prompts) != 1 || driver.prompts[0] != "на чем мы остановились?" {
		t.Fatalf("the real question must be the prompt: %v", driver.prompts)
	}
	if findAttachment(driver.attachments[0], "coddy-conversation.md") == nil {
		t.Fatalf("the compacted transcript was not attached: %v", attachmentNames(driver.attachments[0]))
	}
	entry, ok := dialogues.Load(agent.config.DialoguesPath, sessionID)
	if !ok || entry.URL != newThread {
		t.Fatalf("the new thread was not bound: %+v (ok=%t)", entry, ok)
	}
	if entry.Cwd != cwd || entry.ChatStart != "ghbdtn" {
		t.Fatalf("the binding lost the chat identity: %+v", entry)
	}
	if _, still := dialogues.Load(agent.config.DialoguesPath, "sess_old"); still {
		t.Fatal("the binding of the replaced thread is still there")
	}
	if text := streamedText(t, capture); !strings.Contains(text, "Контекст сжат") {
		t.Fatalf("the handoff was not announced: %q", text)
	}
}

// The compact command summarizes the dialogue with Coddy's instruction and
// seeds a new Google thread with the summary and the recent turns.
func TestCompactCommandMovesTheDialogueToANewThread(t *testing.T) {
	oldThread := "https://www.google.com/search?q=old&udm=50&mtid=aaa&mstk=bbb"
	newThread := "https://www.google.com/search?q=new&udm=50&mtid=ccc&mstk=ddd"
	driver := &scriptDriver{
		answers: []string{"первый ответ", "сводка диалога", "продолжаю"},
		urls:    []string{oldThread, oldThread, newThread},
	}
	factory := &scriptFactory{driver: driver}
	agent, capture := newAgent(t, factory)
	agent.config.HandoffNewThread = true
	sessionID := newSession(t, agent)

	promptText(t, agent, sessionID, "первый вопрос")
	promptText(t, agent, sessionID, "/compact")

	if got := driver.promptAt(1); got != "/compact" {
		t.Fatalf("the summary was not asked from the dialogue: %q", got)
	}
	instruction := driver.attachmentAt(1, "coddy-compaction-instruction.md")
	if instruction == nil || !strings.Contains(string(instruction.Data), "You are compacting the conversation history") {
		t.Fatalf("Coddy's compaction instruction was not attached: %v", driver.attachments)
	}
	if got := driver.promptAt(2); got != "Продолжи работу над исходным запросом." {
		t.Fatalf("the new thread was not seeded: %q", got)
	}
	handoff := driver.attachmentAt(2, "coddy-compacted-context.md")
	if handoff == nil {
		t.Fatal("the compacted context was not attached to the new thread")
	}
	for _, want := range []string{"сводка диалога", "первый вопрос", "первый ответ"} {
		if !strings.Contains(string(handoff.Data), want) {
			t.Fatalf("the handoff is missing %q: %s", want, handoff.Data)
		}
	}
	entry, ok := dialogues.Load(agent.config.DialoguesPath, sessionID)
	if !ok || entry.URL != newThread {
		t.Fatalf("the binding did not move to the new thread: %+v (ok=%t)", entry, ok)
	}
	text := streamedText(t, capture)
	for _, want := range []string{"Контекст сжат", newThread} {
		if !strings.Contains(text, want) {
			t.Fatalf("the answer is missing %q: %q", want, text)
		}
	}
	if factory.driverCount() != 2 {
		t.Fatalf("drivers = %d, want a new tab for the new thread", factory.driverCount())
	}
}

// There is nothing to summarize before the first answer, and the command says
// so instead of asking Google about an empty dialogue.
func TestCompactCommandExplainsAnEmptyDialogue(t *testing.T) {
	driver := &scriptDriver{}
	agent, capture := newAgent(t, &scriptFactory{driver: driver})
	sessionID := newSession(t, agent)

	promptText(t, agent, sessionID, "/compact")

	if len(driver.prompts) != 0 {
		t.Fatalf("Google was asked to compact an empty dialogue: %v", driver.prompts)
	}
	if text := streamedText(t, capture); !strings.Contains(text, "Нечего сжимать") {
		t.Fatalf("streamed = %q", text)
	}
}

// A compacted transcript that arrives in a session which already holds a thread
// must not be answered from that thread: the tab is dropped and the dialogue
// starts over in a new Google thread.
func TestHandoffInTheSameSessionStartsAFreshThread(t *testing.T) {
	driver := &scriptDriver{
		answers: []string{"первый ответ", "продолжаю"},
		urls: []string{
			"https://www.google.com/search?q=one&udm=50&mtid=aaa&mstk=bbb",
			"https://www.google.com/search?q=two&udm=50&mtid=ccc&mstk=ddd",
		},
	}
	factory := &scriptFactory{driver: driver}
	agent, capture := newAgent(t, factory)
	agent.config.HandoffNewThread = true
	sessionID := newSession(t, agent)

	promptText(t, agent, sessionID, "первый вопрос")
	promptText(t, agent, sessionID, coddyHistory(messageMarker, "на чем мы остановились?"))

	if factory.driverCount() != 2 {
		t.Fatalf("the tab of the old thread was reused: drivers=%d", factory.driverCount())
	}
	if !driver.closed {
		t.Fatal("the tab of the old thread was not closed")
	}
	entry, ok := dialogues.Load(agent.config.DialoguesPath, sessionID)
	if !ok || entry.URL != "https://www.google.com/search?q=two&udm=50&mtid=ccc&mstk=ddd" {
		t.Fatalf("binding = %+v (ok=%t)", entry, ok)
	}
	if text := streamedText(t, capture); !strings.Contains(text, "Контекст сжат") {
		t.Fatalf("the handoff was not announced: %q", text)
	}
}

// GOODDY_HANDOFF_NEW_THREAD is off by default: the compacted transcript travels
// as an attachment and the dialogue that is already open continues, so nothing
// is announced about a new thread and the binding stays where it was.
func TestCompactionHandoffKeepsTheCurrentThreadByDefault(t *testing.T) {
	thread := "https://www.google.com/search?q=one&udm=50&mtid=aaa&mstk=bbb"
	driver := &scriptDriver{
		answers: []string{"первый ответ", "продолжаю"},
		urls:    []string{thread, thread},
	}
	factory := &scriptFactory{driver: driver}
	agent, capture := newAgent(t, factory)
	sessionID := newSession(t, agent)

	promptText(t, agent, sessionID, "первый вопрос")
	promptText(t, agent, sessionID, coddyHistory(messageMarker, "на чем мы остановились?"))

	if factory.driverCount() != 1 {
		t.Fatalf("a new tab was opened with the handoff off: drivers=%d", factory.driverCount())
	}
	if driver.closed {
		t.Fatal("the tab of the current thread was closed")
	}
	if got := driver.promptAt(1); got != "на чем мы остановились?" {
		t.Fatalf("the real question must be the prompt: %q", got)
	}
	if driver.attachmentAt(1, "coddy-conversation.md") == nil {
		t.Fatalf("the compacted transcript was not attached: %v", attachmentNames(driver.attachments[1]))
	}
	entry, ok := dialogues.Load(agent.config.DialoguesPath, sessionID)
	if !ok || entry.URL != thread {
		t.Fatalf("the binding did not stay on the current thread: %+v (ok=%t)", entry, ok)
	}
	if text := streamedText(t, capture); strings.Contains(text, "перенесено в новый диалог") {
		t.Fatalf("a new thread was announced with the handoff off: %q", text)
	}
}

// The compact command with the handoff off summarizes the dialogue and continues
// in the thread that is open: one tab, no new binding, the same-thread notice.
func TestCompactCommandKeepsTheDialogueByDefault(t *testing.T) {
	thread := "https://www.google.com/search?q=one&udm=50&mtid=aaa&mstk=bbb"
	driver := &scriptDriver{
		answers: []string{"первый ответ", "сводка диалога", "продолжаю"},
		urls:    []string{thread, thread, thread},
	}
	factory := &scriptFactory{driver: driver}
	agent, capture := newAgent(t, factory)
	sessionID := newSession(t, agent)

	promptText(t, agent, sessionID, "первый вопрос")
	promptText(t, agent, sessionID, "/compact")

	if factory.driverCount() != 1 {
		t.Fatalf("a new tab was opened with the handoff off: drivers=%d", factory.driverCount())
	}
	if driver.closed {
		t.Fatal("the tab of the current thread was closed")
	}
	if driver.attachmentAt(2, "coddy-compacted-context.md") == nil {
		t.Fatal("the compacted context was not attached to the continuation")
	}
	entry, ok := dialogues.Load(agent.config.DialoguesPath, sessionID)
	if !ok || entry.URL != thread {
		t.Fatalf("the binding moved to another thread: %+v (ok=%t)", entry, ok)
	}
	text := streamedText(t, capture)
	if strings.Contains(text, "перенесено в новый диалог") {
		t.Fatalf("a new thread was announced with the handoff off: %q", text)
	}
	if !strings.Contains(text, "Контекст сжат") {
		t.Fatalf("the compaction was not announced: %q", text)
	}
}

// The env switch turns the new-thread handoff on again.
func TestHandoffNewThreadComesFromTheEnvironment(t *testing.T) {
	t.Setenv("GOODDY_HANDOFF_NEW_THREAD", "1")
	if !DefaultConfig().HandoffNewThread {
		t.Fatal("GOODDY_HANDOFF_NEW_THREAD=1 did not turn the handoff on")
	}
	t.Setenv("GOODDY_HANDOFF_NEW_THREAD", "0")
	if DefaultConfig().HandoffNewThread {
		t.Fatal("GOODDY_HANDOFF_NEW_THREAD=0 did not turn the handoff off")
	}
	t.Setenv("GOODDY_HANDOFF_NEW_THREAD", "")
	if DefaultConfig().HandoffNewThread {
		t.Fatal("the handoff must be off by default")
	}
}
