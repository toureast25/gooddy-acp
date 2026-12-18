package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/coddysessions"
	"gooddy-acp/internal/dialogues"
)

// threadDriver knows the turns of one Google dialogue, the way the live driver
// reads them from the reopened thread.
type threadDriver struct {
	fakeDriver
	turns []aimode.ThreadTurn
	reads []string
}

func (d *threadDriver) ReadThread(threadURL string) ([]aimode.ThreadTurn, error) {
	d.reads = append(d.reads, threadURL)
	return d.turns, nil
}

func (d *threadDriver) ResumeThread(threadURL, marker string) (bool, error) {
	return true, nil
}

// threadFactory hands out the one driver whose dialogue turns the test knows.
type threadFactory struct {
	driver *threadDriver
}

func (f *threadFactory) New(ctx context.Context) (Driver, error) {
	return f.driver, nil
}

func transcriptOf(messages ...map[string]any) coddysessions.Transcript {
	return coddysessions.Transcript{Version: 1, Messages: messages}
}

// The answer Coddy received cut is replaced by the whole one Google kept, and a
// second pass changes nothing: the restore is counted from the dialogue every
// time a chat is reopened, not once.
func TestMergeFromDialogReplacesACutAnswer(t *testing.T) {
	transcript := transcriptOf(
		map[string]any{"role": "user", "content": "дай итоговые функции"},
		map[string]any{"role": "assistant", "content": "**Итоговые функции готовы.**"},
	)
	turns := []aimode.ThreadTurn{{
		Question: "дай итоговые функции",
		Answer:   "**Итоговые функции готовы.**\n\n```bsl\nФункция А() Экспорт\nКонецФункции\n```",
	}}
	if changed := mergeFromDialog(&transcript, turns); changed != 1 {
		t.Fatalf("changed = %d, want 1", changed)
	}
	if got, _ := transcript.Messages[1]["content"].(string); !strings.Contains(got, "КонецФункции") {
		t.Fatalf("the answer is still cut: %q", got)
	}
	if again := mergeFromDialog(&transcript, turns); again != 0 {
		t.Fatalf("a second pass changed %d answers", again)
	}
}

// The person's own text is never rewritten, and an answer Coddy holds whole is
// not replaced by a shorter one.
func TestMergeFromDialogKeepsThePersonAndALongerAnswer(t *testing.T) {
	long := strings.Repeat("подробный ответ ", 40)
	transcript := transcriptOf(
		map[string]any{"role": "user", "content": "вопрос"},
		map[string]any{"role": "assistant", "content": long},
	)
	turns := []aimode.ThreadTurn{{Question: "вопрос", Answer: "коротко"}}
	if changed := mergeFromDialog(&transcript, turns); changed != 0 {
		t.Fatalf("changed = %d, want 0", changed)
	}
	if transcript.Messages[0]["content"] != "вопрос" {
		t.Fatalf("the user message was rewritten: %v", transcript.Messages[0]["content"])
	}
}

// A request that travelled as coddy-request.md is recognised by its place in the
// dialogue, and a question asked straight in the browser does not take the place
// of the next Coddy message.
func TestMatchTurnHandlesPointerTurnsAndBrowserQuestions(t *testing.T) {
	turns := []aimode.ThreadTurn{
		{Question: "Запрос целиком — в приложении coddy-request.md. Прочитай его полностью и ответь на него.", Answer: "A1"},
		{Question: "дай итоговые функции", Answer: "A2"},
		{Question: "вопрос, заданный прямо в браузере", Answer: "A3"},
		{Question: "> КОД\n\nпродолжим", Answer: "A4"},
	}
	long := strings.Repeat("длинный текст запроса ", 50)
	if got := matchTurn(turns, 0, long); got != 0 {
		t.Fatalf("a pointer turn was not matched by place: %d", got)
	}
	if got := matchTurn(turns, 1, "дай итоговые функции"); got != 1 {
		t.Fatalf("a matching question was not matched: %d", got)
	}
	if got := matchTurn(turns, 2, "> КОД\n\nпродолжим"); got != 3 {
		t.Fatalf("a browser question took the place of a Coddy message: %d", got)
	}
	if got := matchTurn(turns, 1, "совсем другой вопрос"); got != -1 {
		t.Fatalf("an unrelated message matched turn %d", got)
	}
}

// A chat reopened from history comes back as a fresh ACP session with no
// binding: the transcript is rebuilt from the Google dialogue and the turn goes
// on in that same dialogue.
func TestReopenedChatIsRestoredFromTheDialogue(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	t.Setenv("CODDY_SESSION_ID", "sess_reopened")
	thread := "https://www.google.com/search?q=hi&udm=50&mtid=abc&mstk=def"

	transcript := transcriptOf(
		map[string]any{"role": "user", "content": "#Область ПрограммныйИнтерфейс\n\n// первое сообщение"},
		map[string]any{"role": "assistant", "content": "**Итоговые функции готовы.**"},
		map[string]any{"role": "user", "content": "дай итоговые функции"},
		map[string]any{"role": "assistant", "content": "обрезанный ответ"},
	)
	path := coddysessions.Bundle(home, "sess_reopened")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := transcript.Write(path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dialogues.SaveBinding(dialogues.Path(home), dialogues.Entry{
		SessionID: "gooddy_old",
		URL:       thread,
		Title:     "#Область ПрограммныйИнтерфейс",
		Cwd:       cwd,
		ChatStart: "#Область ПрограммныйИнтерфейс",
	}); err != nil {
		t.Fatal(err)
	}

	driver := &threadDriver{}
	driver.answer = "OK"
	driver.turns = []aimode.ThreadTurn{
		{Question: "Запрос целиком — в приложении coddy-request.md. Прочитай его полностью.", Answer: "целый ответ на первый вопрос: первая функция, вторая функция, третья функция"},
		{Question: "дай итоговые функции", Answer: "целый ответ на второй вопрос"},
	}
	agent := New(Config{Home: home, Version: "test", MaxPromptChars: 8192, CompactEnabled: true, IdleClose: time.Minute},
		&threadFactory{driver: driver})
	capture := newCapture(t)
	agent.SetPeer(capture.peer)

	sessionID := newSessionAt(t, agent, cwd)
	promptText(t, agent, sessionID, "дай итоговые функции")

	restored, err := coddysessions.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := restored.Messages[1]["content"].(string); got != "целый ответ на первый вопрос: первая функция, вторая функция, третья функция" {
		t.Fatalf("the first answer was not restored: %q", got)
	}
	if got, _ := restored.Messages[3]["content"].(string); got != "целый ответ на второй вопрос" {
		t.Fatalf("the cut answer was not restored: %q", got)
	}
	if got, _ := restored.Messages[2]["content"].(string); got != "дай итоговые функции" {
		t.Fatalf("the person's message was rewritten: %q", got)
	}
	if len(driver.reads) != 1 || driver.reads[0] != thread {
		t.Fatalf("the dialogue was not read: %v", driver.reads)
	}
	entry, ok := dialogues.Load(dialogues.Path(home), sessionID)
	if !ok || entry.URL != thread {
		t.Fatalf("the reopened session did not take the dialogue over: %+v (ok=%t)", entry, ok)
	}
	if _, stale := dialogues.Load(dialogues.Path(home), "gooddy_old"); stale {
		t.Fatal("the old binding still holds the dialogue, so the next reopen would find nothing")
	}
}
