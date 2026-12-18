package agent

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"gooddy-acp/internal/aimode"
	"gooddy-acp/internal/coddysessions"
	"gooddy-acp/internal/dialogues"
	"gooddy-acp/internal/jsonx"
)

// ThreadReader is a driver that reopens a saved Google thread and returns every
// turn of it. The restore of a chat reopened from history is built on it.
type ThreadReader interface {
	ReadThread(threadURL string) ([]aimode.ThreadTurn, error)
}

// restoreFromDialog rebuilds the Coddy transcript of this chat from the Google
// dialogue the chat was talking to, and continues that dialogue in this
// session. Coddy opens a chat from history as a fresh ACP session with no
// binding, so without this pass the chat would start a new Google thread and
// keep the answers that came back cut. Each reopen runs the pass again, so the
// transcript is counted from the dialogue, not cached.
func (a *Agent) restoreFromDialog(s *session, driver Driver) bool {
	s.mu.Lock()
	fresh := s.threadURL == "" && s.pendingResume == "" && s.handoffFirst == ""
	cwd := s.cwd
	s.mu.Unlock()
	if !fresh {
		return false
	}
	reader, ok := driver.(ThreadReader)
	if !ok {
		return false
	}
	id, err := coddysessions.Resolve(coddysessions.BaseURL(), coddysessions.Token(), cwd)
	if err != nil {
		a.config.Log("Restore skipped: the Coddy session is unknown: " + err.Error())
		return false
	}
	if id == "" {
		return false
	}
	path := coddysessions.Bundle(a.config.Home, id)
	transcript, err := coddysessions.Read(path)
	if err != nil {
		a.config.Log("Restore skipped: " + err.Error())
		return false
	}
	binding, found := dialogues.FindByChatStart(a.config.DialoguesPath, cwd, firstLine(transcript.FirstUser()))
	if !found {
		return false
	}
	a.attachThread(s, binding)
	turns, err := reader.ReadThread(binding.URL)
	if err != nil {
		a.config.Log("The Google dialogue was not read for the restore: " + err.Error())
		return true
	}
	changed := mergeFromDialog(&transcript, turns)
	if changed == 0 {
		return true
	}
	if err := transcript.Write(path); err != nil {
		a.config.Log("The restored transcript was not written: " + err.Error())
		return true
	}
	a.config.Log(fmt.Sprintf("Restore: %d answers of the Coddy session %s were rebuilt from %d turns of the Google dialogue",
		changed, id, len(turns)))
	return true
}

// attachThread moves the chat's binding onto this provider session and makes
// the turn continue the same Google dialogue. The chat's own first message and
// title are kept, so the binding still names the chat after the turn is saved.
func (a *Agent) attachThread(s *session, binding dialogues.Entry) {
	if binding.SessionID != "" && binding.SessionID != s.id {
		if _, err := dialogues.Delete(a.config.DialoguesPath, binding.SessionID); err != nil {
			a.config.Log("Old dialogue binding was not removed: " + err.Error())
		}
		if _, _, err := dialogues.SaveBinding(a.config.DialoguesPath, dialogues.Entry{
			SessionID: s.id,
			URL:       binding.URL,
			Title:     binding.Title,
			Cwd:       binding.Cwd,
			ChatStart: binding.ChatStart,
		}); err != nil {
			a.config.Log("Restored dialogue binding was not saved: " + err.Error())
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.threadURL = binding.URL
	s.pendingResume = binding.URL
	s.resumeMarker = binding.Title
	if binding.ChatStart != "" {
		s.chatStart = binding.ChatStart
	}
	if binding.Title != "" {
		s.title = binding.Title
	}
}

// mergeFromDialog rewrites the answers of the Coddy transcript from the turns of
// the Google dialogue: an answer that came back cut is replaced by the whole one
// Google kept. The person's own messages stay exactly as they were written, and
// an answer is only replaced when Google's is longer.
func mergeFromDialog(transcript *coddysessions.Transcript, turns []aimode.ThreadTurn) int {
	changed := 0
	next := 0
	for index := 0; index < len(transcript.Messages); index++ {
		message := transcript.Messages[index]
		if jsonx.String(message["role"]) != "user" {
			continue
		}
		answerIndex := index + 1
		if answerIndex >= len(transcript.Messages) || jsonx.String(transcript.Messages[answerIndex]["role"]) != "assistant" {
			continue
		}
		turn := matchTurn(turns, next, jsonx.String(message["content"]))
		if turn < 0 {
			continue
		}
		next = turn + 1
		answer := strings.TrimSpace(turns[turn].Answer)
		current := strings.TrimSpace(jsonx.String(transcript.Messages[answerIndex]["content"]))
		if answer == "" || utf8.RuneCountInString(answer) <= utf8.RuneCountInString(current) {
			continue
		}
		transcript.Messages[answerIndex]["content"] = answer
		changed++
	}
	return changed
}

// matchTurn finds the Google turn that answers this Coddy message. The question
// Google records is the person's own text, except when the whole request went as
// coddy-request.md: such a turn is recognised by its place in the dialogue. The
// lookahead is bounded, so a question asked straight in the browser cannot take
// the place of the next Coddy message.
func matchTurn(turns []aimode.ThreadTurn, from int, userText string) int {
	if from < 0 || from >= len(turns) {
		return -1
	}
	wanted := squashText(userText)
	limit := from + 3
	if limit > len(turns) {
		limit = len(turns)
	}
	for index := from; index < limit; index++ {
		question := turns[index].Question
		if question == "" || pointerQuestion(question) {
			return index
		}
		if matchesQuestion(wanted, question) {
			return index
		}
	}
	return -1
}

// pointerQuestion reports a turn whose question is the pointer to coddy-request.md
// rather than the person's text.
func pointerQuestion(question string) bool {
	lowered := strings.ToLower(question)
	return strings.Contains(lowered, requestFileName) ||
		strings.HasPrefix(lowered, "запрос целиком") ||
		strings.Contains(lowered, "запрос длиннее лимита ввода")
}

func matchesQuestion(wanted, question string) bool {
	got := squashText(question)
	if got == "" || wanted == "" {
		return false
	}
	if got == wanted {
		return true
	}
	got = strings.TrimSuffix(strings.TrimSuffix(got, "…"), "...")
	if got == "" {
		return false
	}
	return strings.HasPrefix(wanted, got) || strings.Contains(wanted, got)
}

func squashText(value string) string {
	return strings.Join(strings.Fields(strings.ToLower(value)), " ")
}
