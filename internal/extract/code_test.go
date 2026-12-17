package extract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A code block belongs to the answer, and Google's own chrome words can appear
// inside it as code. The footer rule must not end the answer at one of them, and
// the file-card rule must not delete them.
func TestLatestResponseKeepsACodeBlock(t *testing.T) {
	page := strings.Join([]string{
		"Режим ИИ",
		`Ответ в режиме ИИ, исходный запрос: "Напиши функцию"`,
		"Вот код:",
		"",
		"```bsl",
		"Процедура Тест()",
		"    // Показать больше",
		`    Сообщить("Ваш файл");`,
		"КонецПроцедуры",
		"```",
		"",
		"ИИ может ошибаться. Проверяйте его ответы.",
	}, "\n")
	want := strings.Join([]string{
		"Вот код:",
		"",
		"```bsl",
		"Процедура Тест()",
		"    // Показать больше",
		`    Сообщить("Ваш файл");`,
		"КонецПроцедуры",
		"```",
	}, "\n")
	if got := LatestResponse(page, DefaultSelectors()); got != want {
		t.Fatalf("LatestResponse = %q, want %q", got, want)
	}
}

// The footer outside the fence still ends the answer: only the code is protected.
func TestLatestResponseStopsAtTheFooterAfterACodeBlock(t *testing.T) {
	page := strings.Join([]string{
		`Ответ в режиме ИИ, исходный запрос: "Напиши функцию"`,
		"```bsl",
		"Процедура Тест()",
		"```",
		"Показать больше",
		"ИИ может ошибаться. Проверяйте его ответы.",
	}, "\n")
	got := LatestResponse(page, DefaultSelectors())
	if !strings.Contains(got, "КонецПроцедуры") && !strings.Contains(got, "Процедура Тест()") {
		t.Fatalf("the code block was cut: %q", got)
	}
	if strings.Contains(got, "ИИ может ошибаться") {
		t.Fatalf("the footer was kept: %q", got)
	}
}

// "Показать больше" and "Ваш файл" inside a fence are code, not the file card.
func TestCleanAnswerTextKeepsChromeWordsInsideACodeBlock(t *testing.T) {
	cases := []string{
		strings.Join([]string{
			"Вот код:",
			"```bsl",
			`Сообщить("Ваш файл");`,
			"```",
			"Показать больше",
		}, "\n"),
		strings.Join([]string{
			"Вот код:",
			"```bsl",
			"Показать больше",
			"```",
		}, "\n"),
	}
	for _, text := range cases {
		if got := CleanAnswerText(text); !strings.Contains(got, "```bsl") {
			t.Fatalf("the code block was removed from %q: got %q", text, got)
		}
	}
	// The card itself is still removed when it follows a finished answer.
	card := strings.Join([]string{"Вот код:", "```bsl", "Процедура Тест()", "```", "", "Ваш файл"}, "\n")
	if got := CleanAnswerText(card); strings.Contains(got, "Ваш файл") {
		t.Fatalf("the trailing file card was kept: %q", got)
	}
}

// The code fixture is a real AI Mode answer with a code block, captured with
// `gooddy inspect --save`. It guards the assumption the serializer depends on:
// the code block lives inside the container of the answer heading, so a root
// taken from that heading reaches it.
func TestCodeFixtureKeepsTheCodeBlockInsideTheAnswerRoot(t *testing.T) {
	path := filepath.Join("..", "..", "test", "fixtures", "google-aimode-code.html")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v (regenerate with: gooddy inspect --save=%s)", err, path)
	}
	page := Parse(string(data))
	result := Answer(page, DefaultSelectors())
	if result.Strategy != "primary" {
		t.Fatalf("strategy = %q, want primary", result.Strategy)
	}
	headings := FindAll(page, `h3[data-ignore-copy]`)
	if len(headings) == 0 {
		t.Fatal("the fixture has no answer heading")
	}
	root := headings[len(headings)-1].Parent
	if root == nil {
		t.Fatal("the answer heading has no parent element")
	}
	blocks := FindAll(root, "pre")
	if len(blocks) == 0 {
		t.Fatal("the code block is outside the answer root: the serializer cannot see it")
	}
	code := blocks[0].TextContent()
	if !strings.Contains(code, "Функция") {
		t.Fatalf("the code block has no code in it: %q", squashed(code)[:min(120, len(squashed(code)))])
	}
}
