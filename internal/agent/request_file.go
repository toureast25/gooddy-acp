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
