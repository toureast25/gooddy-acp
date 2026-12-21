package extract

import "testing"

// Google ends an answer with "Ответ от режима ИИ готов", and the same line from
// an earlier turn stays on the page. Searching the whole page text made a new
// answer look finished on its first paragraph.
func TestCompleteIgnoresTheFooterOfAPreviousTurn(t *testing.T) {
	page := "### Ответ в режиме ИИ\nПервый ответ.\n\nОтвет от режима ИИ готов\n\n" +
		"### Ответ в режиме ИИ\nВторой ответ ещё пишется"
	if Complete(page, DefaultSelectors()) {
		t.Fatal("the footer of a previous turn marked the new answer complete")
	}
	if !Complete("### Ответ в режиме ИИ\nЕдинственный ответ.\n\nОтвет от режима ИИ готов", DefaultSelectors()) {
		t.Fatal("the footer after the only answer was not seen")
	}
}

// The caption Google prints under every code block is page chrome: it landed in
// the answer and split a long listing in two.
func TestCleanAnswerTextDropsTheCodePanelCaptionAndJoinsHalves(t *testing.T) {
	input := "До:\n\n```html\n<div>первая</div>\n```\n\nИспользуйте код с осторожностью.\n\n" +
		"```html\n<div>вторая</div>\n```\n\nПосле."
	want := "До:\n\n```html\n<div>первая</div>\n<div>вторая</div>\n```\n\nПосле."
	if got := CleanAnswerText(input); got != want {
		t.Fatalf("CleanAnswerText = %q, want %q", got, want)
	}
}

func TestCleanAnswerTextDropsTheCaptionInEnglish(t *testing.T) {
	input := "Строка\n\nUse code with caution.\n\nПродолжение"
	if got := CleanAnswerText(input); got != "Строка\n\nПродолжение" {
		t.Fatalf("CleanAnswerText = %q", got)
	}
}

// Two blocks of different languages stay apart: the same words inside a listing
// must survive and blocks are joined only when nothing but the caption separated
// them.
func TestCleanAnswerTextKeepsCaptionsInsideACodeBlock(t *testing.T) {
	input := "```markdown\nUse code with caution.\n```"
	if got := CleanAnswerText(input); got != input {
		t.Fatalf("CleanAnswerText = %q, want the block untouched", got)
	}
}

func TestCleanAnswerTextKeepsBlocksOfDifferentLanguagesApart(t *testing.T) {
	input := "```bsl\nА\n```\n\n```json\n{\"a\": 1}\n```"
	if got := CleanAnswerText(input); got != input {
		t.Fatalf("CleanAnswerText = %q, want both blocks separate", got)
	}
}
