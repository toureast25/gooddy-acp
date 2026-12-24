package agent

import (
	"fmt"
	"strings"

	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/prompts"
	"gooddy-acp/internal/tools"
)

// requestFileName is the readable carrier of a request that does not fit into
// the AI Mode input field. Attachments are not counted against
// GOODDY_GOOGLE_PROMPT_MAX_CHARS, so a long paste travels here untouched.
const requestFileName = "coddy-request.md"

// pointerPrompt is what the person's request shrinks to in the input field when
// the full text goes as a file. It must stay short: the whole point is that the
// typed text is far below the input limit.
//
// The file is not named here on purpose. Google gives the model the content of
// every attachment but not their names, so a pointer that names the file makes
// the answer start with «Файл coddy-request.md недоступен» even though the whole
// request arrived: the model just cannot match what it was given to that name.
const pointerPrompt = "Запрос целиком — в приложенном файле запроса. " +
	"Прочитай его полностью и ответь на него. Если вложенных файлов нет, скажи об этом прямо."

// pointerPromptInline is the prefix of the retry prompt when the attachment
// channel is not available: the same instruction, without promising a file.
const pointerPromptInline = "Запрос длиннее лимита ввода Google AI Mode, поэтому ниже он приведён обрезанным."

// inlineOverflowNote is appended to a cut prompt so the person sees why the
// answer cannot be complete, and Google does not guess about missing text.
const inlineOverflowNote = "\n\n[…текст запроса обрезан по лимиту Google AI Mode %d символов; " +
	"продолжение потеряно — попросите пользователя приложить запрос файлом.]"

// inlineResultsOverflowNote is appended when a tool round repeats without its
// results attachment: Google never sees the file, so the cut is spelled out.
const inlineResultsOverflowNote = "\n\n[…результаты инструментов приведены обрезанно по лимиту Google AI Mode " +
	"%d символов; вложенный файл результатов не прикрепился.]"

// roundDigest keeps what the model wrote in the earlier rounds of this turn so
// the next round, which starts on a clean page, still sees its own code and
// decisions.
func roundDigest(answers []string) []any {
	digest := make([]any, 0, len(answers))
	for index, answer := range answers {
		digest = append(digest, map[string]any{
			"round":  index + 1,
			"answer": cutRunes(strings.TrimSpace(answer), 12000),
		})
	}
	return digest
}

// requestFile carries the whole request as a readable Markdown attachment.
func requestFile(text string) aimode.Attachment {
	return aimode.Attachment{Name: requestFileName, Data: []byte(text)}
}

// resultsFileName is the readable carrier of one round of tool results when they
// do not fit the AI Mode input field together with the round prompt. Attachments
// are not counted against GOODDY_GOOGLE_PROMPT_MAX_CHARS, so a long listing of a
// document travels here untouched. The name is the one a custom prompt template
// points at ("результаты во вложенном файле gooddy-tool-results").
const resultsFileName = "gooddy-tool-results.md"

// resultsPointer replaces the results in the prompt when they go as a file. Like
// pointerPrompt it does not name the file: Google gives the model the content of
// an attachment but not its name.
const resultsPointer = "Результаты вызова инструментов — в приложенном файле с результатами. " +
	"Прочитай их полностью и продолжи выполнение: сделай следующий одиночный вызов инструмента " +
	"блоком gooddy-tools или дай финальный ответ без блока."

// resultsFile carries one round of tool results as a readable attachment: the
// whole text of every result, without the window the prompt uses.
func resultsFile(results []tools.CallResult) aimode.Attachment {
	var builder strings.Builder
	for _, result := range results {
		text := result.Text
		if result.IsError && !strings.HasPrefix(text, "Error:") {
			text = "Error: " + text
		}
		builder.WriteString("## " + result.Call.ID + "\n\n")
		builder.WriteString(strings.TrimSpace(text))
		builder.WriteString("\n\n")
	}
	return aimode.Attachment{Name: resultsFileName, Data: []byte(builder.String())}
}

// overPromptLimit reports whether a text does not fit the AI Mode input.
func overPromptLimit(text string, limit int) bool {
	return limit > 0 && runeLen(text) > limit
}

func runeLen(text string) int {
	return len([]rune(text))
}

// cutRunes keeps at most budget runes, preferring the end of a line.
func cutRunes(text string, budget int) string {
	if budget <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= budget {
		return text
	}
	head := string(runes[:budget])
	if index := strings.LastIndex(head, "\n"); index > 0 {
		return strings.TrimRight(head[:index], "\r\n")
	}
	return head
}

// inlineFallbackPrompt is the retry prompt used when the attachments could not
// be uploaded: the request is cut to the input limit and the cut is spelled out,
// because an unconditional pointer would promise a file that is not there.
func inlineFallbackPrompt(promptSet prompts.Set, text string, limit int, round int, pending []tools.CallResult) string {
	if limit <= 0 {
		return text
	}
	note := fmt.Sprintf(inlineOverflowNote, limit)
	if round == 0 {
		return pointerPromptInline + "\n\n" + cutRunes(text, limit-runeLen(note)-runeLen(pointerPromptInline)-2) + note
	}
	overhead := runeLen(followUpPrompt(promptSet, "", pending))
	question := pointerPromptInline + "\n\n" + cutRunes(text, limit-overhead-runeLen(note)-runeLen(pointerPromptInline)-2) + note
	rendered := followUpPrompt(promptSet, question, pending)
	if runeLen(rendered) <= limit {
		return rendered
	}
	return pointerPromptInline + "\n\n" + cutRunes(rendered, limit-runeLen(note)-runeLen(pointerPromptInline)-2) + note
}

// followUpResultsInlinePrompt repeats a tool round after its attachments were
// dropped: the results travel inline instead of in the file Google never took,
// cut to the input limit so the retry itself is not refused.
func followUpResultsInlinePrompt(promptSet prompts.Set, question string, pending []tools.CallResult, limit int) string {
	if limit <= 0 {
		return followUpPromptWithResults(promptSet, question, inlineResults(pending, 0))
	}
	note := fmt.Sprintf(inlineResultsOverflowNote, limit)
	overhead := runeLen(followUpPromptWithResults(promptSet, question, ""))
	budget := limit - overhead - runeLen(note) - 2
	if budget < 0 {
		budget = 0
	}
	rendered := followUpPromptWithResults(promptSet, question, inlineResults(pending, budget))
	if runeLen(rendered)+runeLen(note) <= limit {
		return rendered + note
	}
	return cutRunes(rendered, limit-runeLen(note)-2) + note
}
