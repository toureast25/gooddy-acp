package aimode

import (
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
