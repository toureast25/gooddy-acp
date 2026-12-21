package aimode

import "testing"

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
