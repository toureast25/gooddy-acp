package aimode

import (
	"context"
	"strings"
	"testing"
	"time"

	"gooddy-acp/internal/extract"
)

func TestAnswerPrefersStructuredBlock(t *testing.T) {
	browser := &Browser{config: DefaultConfig()}
	snapshot := Snapshot{Answer: "OK", Text: "AI Mode response\nOK\nAI Mode response is ready"}
	if got := browser.answerOf(snapshot); got != "OK" {
		t.Fatalf("answer = %q", got)
	}
	if got := browser.strategyOf(snapshot); got != "primary" {
		t.Fatalf("strategy = %q", got)
	}
}

// The inline [data-subtree="aimfl"] spans hold only the first fragment of a
// multi-paragraph answer. The serialized block is the real answer and must win
// over the fragment even when both are present.
func TestAnswerPrefersSerializedMarkdownOverInlineFragment(t *testing.T) {
	browser := &Browser{config: DefaultConfig()}
	snapshot := Snapshot{
		Answer:   "Сейчас во",
		Markdown: "### Ответ в режиме ИИ\n\nСейчас во Владивостоке около 0 °C.\n\n- Ветер 3 м/с\n\nИИ может ошибаться. Проверяйте его ответы.",
	}
	got := browser.answerOf(snapshot)
	if !strings.Contains(got, "Владивостоке около 0 °C") || !strings.Contains(got, "Ветер 3 м/с") {
		t.Fatalf("answer = %q", got)
	}
	if strings.Contains(got, "ИИ может ошибаться") {
		t.Fatalf("the footer leaked into the answer: %q", got)
	}
	if headings := countAnswerHeadings(snapshot.Markdown, browser.config.Selectors.HeadingPattern); headings != 1 {
		t.Fatalf("headings = %d", headings)
	}
}

func TestAnswerFallsBackToTheLatestTextResponse(t *testing.T) {
	browser := &Browser{config: DefaultConfig()}
	snapshot := Snapshot{Text: "Ответ ИИ\nfirst\nОтвет ИИ\nOK\nОтвет от режима ИИ готов"}
	if got := browser.answerOf(snapshot); got != "OK" {
		t.Fatalf("answer = %q", got)
	}
	if got := browser.strategyOf(snapshot); got != "text" {
		t.Fatalf("strategy = %q", got)
	}
	if !extract.Complete(snapshot.Text, browser.config.Selectors) {
		t.Fatal("the ready footer must mark the answer complete")
	}
}

// Google sometimes keeps every block of the dialogue under one parent, so the
// serialized block covers several answers. The answer of this turn must be the
// part after the last response heading, never the whole conversation.
func TestAnswerNarrowsAWholeDialogueBlockToTheLastResponse(t *testing.T) {
	browser := &Browser{config: DefaultConfig()}
	snapshot := Snapshot{Markdown: "### Ответ в режиме ИИ, исходный запрос: \"первый\"\n\nПервый ответ.\n\n" +
		"### Ответ в режиме ИИ, исходный запрос: \"второй\"\n\nВторой ответ.\n\n```bsl\nФункция А() Экспорт\nКонецФункции\n```\n\n" +
		"Попробовать без персонализации"}
	got := browser.answerOf(snapshot)
	if !strings.Contains(got, "Второй ответ") || !strings.Contains(got, "КонецФункции") {
		t.Fatalf("the answer of this turn is missing: %q", got)
	}
	if strings.Contains(got, "Первый ответ") {
		t.Fatalf("the previous answer leaked into this one: %q", got)
	}
}

func TestDefaultConfigMatchesTheNodeDefaults(t *testing.T) {
	t.Setenv("GOODDY_GOOGLE_URL", "")
	t.Setenv("GOODDY_TIMEOUT_MS", "")
	t.Setenv("GOODDY_POLL_INTERVAL_MS", "")
	t.Setenv("GOODDY_TAB_LOAD_TIMEOUT_MS", "")
	t.Setenv("GOODDY_GOOGLE_PROMPT_MAX_CHARS", "")
	config := DefaultConfig()
	if config.URL != "https://www.google.com/aimode?udm=50&nfpr=1" {
		t.Fatalf("url = %q", config.URL)
	}
	if config.Timeout != 240*time.Second || config.PollInterval != 500*time.Millisecond {
		t.Fatalf("timeouts = %s / %s", config.Timeout, config.PollInterval)
	}
	if config.MaxPromptChars != 8192 {
		t.Fatalf("max prompt = %d", config.MaxPromptChars)
	}
}

func TestConfigReadsEnvironmentOverrides(t *testing.T) {
	t.Setenv("GOODDY_GOOGLE_URL", "https://example.test/aimode")
	t.Setenv("GOODDY_TIMEOUT_MS", "9000")
	t.Setenv("GOODDY_POLL_INTERVAL_MS", "250")
	t.Setenv("GOODDY_GOOGLE_PROMPT_MAX_CHARS", "123")
	config := DefaultConfig()
	if config.URL != "https://example.test/aimode" {
		t.Fatalf("url = %q", config.URL)
	}
	if config.Timeout != 9*time.Second || config.PollInterval != 250*time.Millisecond {
		t.Fatalf("timeouts = %s / %s", config.Timeout, config.PollInterval)
	}
	if config.MaxPromptChars != 123 {
		t.Fatalf("max prompt = %d", config.MaxPromptChars)
	}
}

func TestWithDefaultsFillsZeroValues(t *testing.T) {
	config := Config{}.withDefaults()
	defaults := DefaultConfig()
	if config.URL != defaults.URL || config.Timeout != defaults.Timeout || config.Selectors.HeadingPattern == nil {
		t.Fatalf("defaults were not applied: %#v", config)
	}
}

func TestBlankURL(t *testing.T) {
	for _, value := range []string{"", "about:blank", " ABOUT:BLANK "} {
		if !isBlankURL(value) {
			t.Fatalf("isBlankURL(%q) = false", value)
		}
	}
	if isBlankURL("https://www.google.com/aimode") {
		t.Fatal("a real page must not be blank")
	}
}

// The limit is a last resort: the error must tell the person what to do
// instead of surfacing as a bare internal error.
func TestOversizedPromptErrorIsActionable(t *testing.T) {
	browser := &Browser{config: Config{MaxPromptChars: 4, Timeout: time.Minute, PollInterval: time.Millisecond}}
	_, err := browser.AskContext(context.Background(), "12345", nil)
	if err == nil {
		t.Fatal("a prompt over the limit must fail")
	}
	for _, want := range []string{"5 символов", "при лимите 4", "GOODDY_GOOGLE_PROMPT_MAX_CHARS", "Приложите запрос файлом"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v", err)
		}
	}
}

func TestLooksLikeRegularSearch(t *testing.T) {
	if !looksLikeRegularSearch("Обзор от ИИ: краткий ответ") {
		t.Fatal("an AI Overview page must be recognised")
	}
	if !looksLikeRegularSearch("AI Overview: a short answer") {
		t.Fatal("the English AI Overview page must be recognised")
	}
	if looksLikeRegularSearch("Чат в режиме ИИ\nОбзор от ИИ") {
		t.Fatal("a real AI Mode chat must not be mistaken for a search page")
	}
	if looksLikeRegularSearch("") {
		t.Fatal("an empty page must not be recognised")
	}
}

func TestAiModeUnavailable(t *testing.T) {
	if !aiModeUnavailable("Режим ИИ пока недоступен для вашего устройства или аккаунта.") {
		t.Fatal("the Russian unavailable notice must be recognised")
	}
	if !aiModeUnavailable("AI Mode is not available for your device or account.") {
		t.Fatal("the English unavailable notice must be recognised")
	}
	if aiModeUnavailable("Здравствуйте, Вячеслав! Что вас интересует?") {
		t.Fatal("a working AI Mode page must not be marked unavailable")
	}
}
