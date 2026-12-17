package agent

import (
	"regexp"
	"strings"

	"gooddy-acp/internal/aimode"
)

// Coddy compacts a long conversation and resends the compacted transcript as a
// regular user message:
//
//	The conversation so far, which you are continuing. Answer the last user message.
//
//	## User
//	...
//	## User (the message to answer)
//	<the actual new message>
//
// Google AI Mode already keeps the dialogue on its side, and the transcript is
// large enough to hit the prompt limit on its own. The transcript therefore
// travels as the coddy-conversation.md attachment and only the real message
// stays in the prompt. Ported from splitHistoryPrompt in src/history.js.
var (
	conversationHead = regexp.MustCompile(`(?im)^The conversation so far, which you are continuing\b`)
	answerMarker     = regexp.MustCompile(`(?m)^##[ \t]*(?:User|Пользователь)[ \t]*\((?:the message to answer|сообщение, на которое нужно ответить)\)[ \t]*$`)
)

// splitHistoryPrompt separates the compacted transcript from the message to
// answer. ok is false for an ordinary prompt or a transcript without a marker.
func splitHistoryPrompt(text string) (history string, message string, ok bool) {
	if !conversationHead.MatchString(text) {
		return "", "", false
	}
	marker := answerMarker.FindStringIndex(text)
	if marker == nil {
		return "", "", false
	}
	message = strings.TrimSpace(text[marker[1]:])
	history = strings.TrimSpace(text[:marker[0]])
	if message == "" || history == "" {
		return "", "", false
	}
	return history, message, true
}

// conversationAttachment carries the compacted transcript as a readable file.
func conversationAttachment(history string) aimode.Attachment {
	return aimode.Attachment{Name: "coddy-conversation.md", Data: []byte(history)}
}
