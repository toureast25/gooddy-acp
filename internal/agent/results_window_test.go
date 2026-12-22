package agent

import (
	"fmt"
	"strings"
	"testing"

	"gooddy-acp/internal/prompts"
	"gooddy-acp/internal/tools"
)

// The window of a result follows the call: a read of a document is the text the
// next step has to rewrite, a listing is a list of hits, anything else stays a
// status line.
func TestResultWindowFollowsTheCall(t *testing.T) {
	cases := []struct {
		name string
		call tools.Call
		want int
	}{
		{
			name: "a read of 120 lines gets room for them",
			call: tools.Call{ID: "read", Arguments: map[string]any{"path": "a.bsl", "limit": int64(120)}},
			want: 120 * readLineRunes,
		},
		{
			name: "a read without a limit uses the default page",
			call: tools.Call{ID: "read", Arguments: map[string]any{"path": "a.bsl"}},
			want: 300 * readLineRunes,
		},
		{
			name: "a one-line read still keeps a usable window",
			call: tools.Call{ID: "read", Arguments: map[string]any{"path": "a.bsl", "limit": int64(1)}},
			want: readMinRunes,
		},
		{
			name: "a listing keeps its own window",
			call: tools.Call{ID: "grep", Arguments: map[string]any{"pattern": "x"}},
			want: listingResultRunes,
		},
		{
			name: "any other tool stays a status line",
			call: tools.Call{ID: "run_command", Arguments: map[string]any{"command": "dir"}},
			want: defaultResultRunes,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := resultRunes(test.call); got != test.want {
				t.Fatalf("resultRunes(%s) = %d, want %d", test.call.ID, got, test.want)
			}
		})
	}
}

// A read result carries the document itself: the round after it starts in a
// fresh Google thread, so a window of 600 characters left the model with nothing
// to rewrite and it read the same file again.
func TestInlineResultsKeepsTheTextOfARead(t *testing.T) {
	document := strings.Repeat("строка модуля\n", 200)
	rendered := inlineResults([]tools.CallResult{{
		Call: tools.Call{ID: "read", Arguments: map[string]any{"path": "a.bsl", "limit": int64(120)}},
		Text: document,
	}}, 0)
	if strings.HasSuffix(rendered, "…") && !strings.Contains(rendered, strings.Repeat("строка модуля\n", 100)) {
		t.Fatalf("the read result was cut too early: %q", rendered)
	}
	if len([]rune(rendered)) < 2000 {
		t.Fatalf("inlineResults = %d characters, want the whole document", len([]rune(rendered)))
	}
}

func TestInlineResultsKeepsOtherToolsShort(t *testing.T) {
	rendered := inlineResults([]tools.CallResult{{
		Call: tools.Call{ID: "run_command"},
		Text: strings.Repeat("x", 5000),
	}}, 0)
	if got := len([]rune(rendered)); got > defaultResultRunes+len("- run_command: ")+1 {
		t.Fatalf("inlineResults = %d characters, want them cut to the status window", got)
	}
}

// Results that do not fit the input field together with the round prompt travel
// as a file, and the prompt keeps a pointer that does not name that file.
func TestResultsOverTheLimitTravelAsAFile(t *testing.T) {
	results := []tools.CallResult{{
		Call: tools.Call{ID: "read", Arguments: map[string]any{"path": "a.bsl", "limit": int64(400)}},
		Text: strings.Repeat("строка модуля\n", 400),
	}}
	attachment := resultsFile(results)
	if attachment.Name != resultsFileName {
		t.Fatalf("attachment name = %q, want %q", attachment.Name, resultsFileName)
	}
	if !strings.Contains(string(attachment.Data), "## read") {
		t.Fatalf("attachment = %q", string(attachment.Data))
	}
	if len(attachment.Data) < 4000 {
		t.Fatalf("attachment = %d bytes, want the whole read", len(attachment.Data))
	}
	if strings.Contains(resultsPointer, resultsFileName) {
		t.Fatalf("the pointer names the file: %q", resultsPointer)
	}
	rendered := followUpPromptWithResults(prompts.Set{
		"toolResults": "Исходная задача пользователя:\n{question}\n\nРезультаты вызова инструментов:\n{results}",
	}, "задача", resultsPointer)
	if !strings.Contains(rendered, resultsPointer) || strings.Contains(rendered, "строка модуля") {
		t.Fatalf("prompt = %q", rendered)
	}
	if !strings.Contains(rendered, "задача") {
		t.Fatalf("prompt lost the question: %q", rendered)
	}
}

func TestInlineResultsHonoursTheBudget(t *testing.T) {
	results := []tools.CallResult{
		{Call: tools.Call{ID: "read", Arguments: map[string]any{"limit": int64(200)}}, Text: strings.Repeat("a", 20000)},
		{Call: tools.Call{ID: "read", Arguments: map[string]any{"limit": int64(200)}}, Text: strings.Repeat("b", 20000)},
	}
	rendered := inlineResults(results, 3000)
	if got := len([]rune(rendered)); got > 3200 {
		t.Fatalf("inlineResults = %d characters, want them capped to the budget: %s", got, fmt.Sprint(rendered[:200]))
	}
	if !strings.Contains(rendered, "…") {
		t.Fatalf("budget cut left no mark: %q", rendered)
	}
}

// A six-kilobyte follow-up prompt ended with Google's «Что-то пошло не так»: the
// results of a round go as an attached file well before the whole prompt limit,
// and a template that promises a file never gets the results dumped inline.
func TestResultsGoAsAFileWhenTheTemplatePromisesOne(t *testing.T) {
	custom := prompts.Set{
		"toolResults": "Результаты выполнения инструментов находятся во вложенном файле gooddy-tool-results. " +
			"Продолжи выполнение задачи: сделай следующий одиночный вызов инструмента или дай финальный ответ без блока gooddy-tools.",
	}
	results := []tools.CallResult{{
		Call: tools.Call{ID: "read", Arguments: map[string]any{"limit": int64(200)}},
		Text: strings.Repeat("строка модуля\n", 400),
	}}
	inline := followUpPromptWithResults(custom, "задача", inlineResults(results, 0))
	if !resultsNeedFile(custom, inline, 8192) {
		t.Fatalf("a template without {results} must send the results as a file")
	}
	shipped := followUpPromptWithResults(custom, "задача", resultsPromptText(custom))
	if shipped != "Исходная задача пользователя:\nзадача\n\n"+custom.Text("toolResults") {
		t.Fatalf("prompt with a file = %q", shipped)
	}
	if strings.Contains(shipped, "строка модуля") {
		t.Fatalf("the file prompt still carries the results inline: %q", shipped)
	}
	if got := len([]rune(shipped)); got > roundPromptBudget {
		t.Fatalf("prompt = %d characters, want it under %d", got, roundPromptBudget)
	}
}

func TestResultsStayInlineWhileThePromptIsShort(t *testing.T) {
	template := prompts.Set{"toolResults": "Задача: {question}\n\nРезультаты:\n{results}\nПродолжи."}
	results := []tools.CallResult{{
		Call: tools.Call{ID: "run_command"},
		Text: "ok",
	}}
	prompt := followUpPromptWithResults(template, "задача", inlineResults(results, 0))
	if resultsNeedFile(template, prompt, 8192) {
		t.Fatalf("a short prompt with {results} must stay inline: %q", prompt)
	}
	if got := resultsPromptText(template); got != resultsPointer {
		t.Fatalf("pointer text = %q", got)
	}
}
