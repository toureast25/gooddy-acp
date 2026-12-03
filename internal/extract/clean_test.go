package extract

import (
	"strings"
	"testing"
)

func TestCleanAnswerTextRemovesSeparateTrailingCard(t *testing.T) {
	cases := map[string]string{
		"**gooddy-acp**\n\n- Ваш файл\n\n   \n": "**gooddy-acp**",
		"OK\n\n- Your file\n\n   \n":            "OK",
		"OK\n\nПоказать больше\n":               "OK",
	}
	for input, want := range cases {
		if got := CleanAnswerText(input); got != want {
			t.Fatalf("CleanAnswerText(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestCleanAnswerTextKeepsArtifactInsideAnswer(t *testing.T) {
	text := "Вопрос:\n\n- Ваш файл\n\nЭто часть ответа."
	if got := CleanAnswerText(text); got != text {
		t.Fatalf("inside answer = %q", got)
	}
}

func TestCleanAnswerTextKeepsCardWithoutBlankBoundary(t *testing.T) {
	text := "Продолжение строки\n- Ваш файл"
	if got := CleanAnswerText(text); got != text {
		t.Fatalf("glued card = %q", got)
	}
}

func TestLatestResponseKeepsClosingQuestionAfterFileCard(t *testing.T) {
	markdown := "Ответ в режиме ИИ, исходный запрос: \"test\"\n\nТекст\n\n- Ваш файл\n\nПродолжение.\n\nЕсть ли вопросы?\n\nОтвет от режима ИИ готов"
	answer := CleanAnswerText(LatestResponse(markdown, DefaultSelectors()))
	if !strings.Contains(answer, "Продолжение.") || !strings.Contains(answer, "Есть ли вопросы?") {
		t.Fatalf("answer lost the closing question: %q", answer)
	}
	if strings.HasSuffix(answer, "Ответ от режима ИИ готов") {
		t.Fatalf("answer kept the footer: %q", answer)
	}
}

func TestLatestResponseStripsMarkdownHeadingHashes(t *testing.T) {
	if got := LatestResponse("### Ответ ИИ\nOK", DefaultSelectors()); got != "OK" {
		t.Fatalf("answer = %q", got)
	}
}
