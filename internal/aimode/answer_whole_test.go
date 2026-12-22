package aimode

import (
	"testing"
	"time"
)

func TestWholeAnswerSeesACutInsideCode(t *testing.T) {
	cases := []struct {
		name   string
		answer string
		want   bool
	}{
		{
			name:   "cut on an open bracket inside a listing",
			answer: "Готово.\n\n```js\nconst pts = [",
			want:   false,
		},
		{
			name:   "whole listing with a closed bracket",
			answer: "Готово.\n\n```js\nconst pts = [1, 2]\n```",
			want:   true,
		},
		{
			name:   "cut inside inline code",
			answer: "Имя: `Маппинг",
			want:   false,
		},
		{
			name:   "bracket opened in prose",
			answer: "Список (первый пункт",
			want:   false,
		},
		{
			name:   "a stray closing bracket in prose is normal wording",
			answer: "Список пунктов 1)",
			want:   true,
		},
		{
			name:   "links keep their brackets in balance",
			answer: "См. [документ](https://example.com) и всё.",
			want:   true,
		},
		{
			name:   "a streamed tool call is not whole until it parses",
			answer: "```gooddy-tools\n{\"tool\": \"write\", \"arguments\": {\"path\": \"a.txt\"",
			want:   false,
		},
		{
			name:   "a complete tool call is whole",
			answer: "```gooddy-tools\n{\"tool\": \"write\", \"arguments\": {\"path\": \"a.txt\", \"content\": \"x\"}}\n```",
			want:   true,
		},
		{
			// Google writes a Windows path without escaping the backslashes: the
			// parser repairs that, so the wait loop must not call it cut and hold
			// the turn until the timeout.
			name:   "a tool call with an unescaped windows path is whole",
			answer: "```gooddy-tools\n{\"tool\": \"read\", \"arguments\": {\"path\": \"C:\\Users\\8083\\file.bsl\", \"limit\": 120}}\n```",
			want:   true,
		},
		{
			name:   "an empty answer is never whole",
			answer: "   \n",
			want:   false,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := wholeAnswer(test.answer); got != test.want {
				t.Fatalf("wholeAnswer(%q) = %t, want %t", test.answer, got, test.want)
			}
		})
	}
}

// Only whole blocks are streamed while Google writes: an inline run can change
// from "word" to "**word**" when it closes, and the unfinished tail has to wait
// for the final flush.
func TestStableMarkdownPrefixHoldsBackTheUnfinishedBlock(t *testing.T) {
	if got := stableMarkdownPrefix("Первый абзац.\n\nВторой абзац начин"); got != "Первый абзац.\n\n" {
		t.Fatalf("prefix = %q", got)
	}
	if got := stableMarkdownPrefix("Текст.\n\n```js\nconst a = [\n"); got != "Текст.\n\n" {
		t.Fatalf("prefix inside a fence = %q", got)
	}
	if got := stableMarkdownPrefix("Одна строка без конца"); got != "" {
		t.Fatalf("prefix of a single block = %q, want empty", got)
	}
}

// A finished block whose text still reads as cut must not hold the wait until
// the timeout: Google has already written everything it is going to write.
// AI Mode's own failure notice means no answer is coming: waiting for one only
// burns the whole timeout, so the wait loop ends on it at once.
func TestGoogleFailureNoticeIsRecognised(t *testing.T) {
	failed := []string{
		"…Что-то пошло не так. Повторите попытку. Перейти к предыдущему запросу…",
		"Something went wrong. Please try again.",
	}
	for _, text := range failed {
		if !googleFailed(text) {
			t.Fatalf("googleFailed(%q) = false", text)
		}
	}
	normal := "Готово. Ошибок нет. Что-то пошло не так пишут только в логах приложения."
	if googleFailed(normal) {
		t.Fatalf("googleFailed(%q) = true, want false", normal)
	}
}

func TestAnswerDoneTakesASettledAnswerAfterTheWindowEvenIfItReadsCut(t *testing.T) {
	window := 30 * time.Second
	cut := "Готово.\n\n```js\nconst pts = ["
	cases := []struct {
		name      string
		snapshot  Snapshot
		stable    int
		unchanged time.Duration
		want      bool
	}{
		{
			name:      "a settled block that reads cut still waits a moment",
			snapshot:  Snapshot{Settled: true},
			stable:    2,
			unchanged: time.Second,
			want:      false,
		},
		{
			name:      "a settled block stops waiting after the silence window",
			snapshot:  Snapshot{Settled: true},
			stable:    3,
			unchanged: window,
			want:      true,
		},
		{
			name:      "a completed block stops waiting after the silence window",
			snapshot:  Snapshot{Complete: true},
			stable:    3,
			unchanged: window,
			want:      true,
		},
		{
			name:      "silence alone needs twice the window for a cut answer",
			snapshot:  Snapshot{},
			stable:    40,
			unchanged: window,
			want:      false,
		},
		{
			name:      "twice the window ends an answer that reads cut",
			snapshot:  Snapshot{},
			stable:    40,
			unchanged: 2 * window,
			want:      true,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got := answerDone(false, test.snapshot, cut, test.stable, test.unchanged, window)
			if got != test.want {
				t.Fatalf("answerDone(%+v, stable=%d, unchanged=%s) = %t, want %t",
					test.snapshot, test.stable, test.unchanged, got, test.want)
			}
		})
	}
}
