package extract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixture is the same file the JavaScript contract test uses: one real
// answer block, captured with `node bin/gooddy-acp.js inspect --save`. Both
// implementations must read it the same way, which is what parity means here.
func fixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join("..", "..", "test", "fixtures", "google-aimode.html")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture: %v (regenerate with: node bin/gooddy-acp.js inspect --save)", err)
	}
	return string(data)
}

func TestPrimaryExtractionOnRealMarkup(t *testing.T) {
	result := Answer(Parse(fixture(t)), DefaultSelectors())
	if result.Strategy != "primary" {
		t.Fatalf("strategy = %q, want primary", result.Strategy)
	}
	if !result.Complete {
		t.Fatal("the answer block is not marked complete")
	}
	if !strings.Contains(result.Heading, "Ответ в режиме ИИ") {
		t.Fatalf("heading = %q", result.Heading)
	}
	if !strings.EqualFold(strings.TrimSpace(result.Answer), "OK") {
		t.Fatalf("answer = %q, want OK", result.Answer)
	}
}

func TestLatestResponseReadsTheTextFallback(t *testing.T) {
	page := strings.Join([]string{
		"Режим ИИ",
		`Ответ в режиме ИИ, исходный запрос: "test"`,
		"Первая строка.",
		"Вторая строка.",
		"ИИ может ошибаться. Проверяйте его ответы.",
		"Ответ от режима ИИ готов.",
	}, "\n")
	selectors := DefaultSelectors()
	if got := LatestResponse(page, selectors); got != "Первая строка.\nВторая строка." {
		t.Fatalf("LatestResponse = %q", got)
	}
	if !Complete(page, selectors) {
		t.Fatal("the ready footer was not recognised")
	}
	if Blocked(page, selectors) {
		t.Fatal("an ordinary page was reported as blocked")
	}
}

func TestFindAllMatchesTagsAndAttributes(t *testing.T) {
	page := Parse(`<div data-subtree="aimc"><h3 data-ignore-copy=""><span>Заголовок</span></h3><span data-subtree="aimfl">Ответ</span></div>`)
	if got := len(FindAll(page, `[data-subtree]`)); got != 2 {
		t.Fatalf("data-subtree nodes = %d, want 2", got)
	}
	if got := len(FindAll(page, `h3[data-ignore-copy]`)); got != 1 {
		t.Fatalf("heading nodes = %d, want 1", got)
	}
	if got := len(FindAll(page, `[data-subtree="aimfl"]`)); got != 1 {
		t.Fatalf("container nodes = %d, want 1", got)
	}
	if got := len(FindAll(page, "h2, h3")); got != 1 {
		t.Fatalf("alternative selector nodes = %d, want 1", got)
	}
}

func TestAPageThatIsStillThinkingHasNoAnswer(t *testing.T) {
	result := Answer(Parse(`<div><h3 data-ignore-copy="">Режим ИИ</h3><span>Думаю</span></div>`), DefaultSelectors())
	if result.Strategy != "none" {
		t.Fatalf("strategy = %q, want none", result.Strategy)
	}
}
