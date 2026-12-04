// Package ledger reads the message ledger the Node provider writes, so the Go
// provider can show an answer that never reached Coddy instead of sending the
// message to Google again.
package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gooddy-acp/internal/jsonx"
)

// Entry is one sent message and the answer that belongs to it.
type Entry struct {
	Key         string
	ChatID      string
	SessionID   string
	TurnIndex   int
	Round       int
	Text        string
	Status      string
	Answer      string
	DialogueURL string
	SentAt      string
	AnsweredAt  string
}

// Path is where the Node provider keeps its ledger.
func Path(home string) string {
	return filepath.Join(home, "gooddy", "message-ledger.jsonl")
}

// Key identifies one sent message. It is built from the user's own text and the
// turn numbers, never from the request document, so compaction cannot change it
// and a retry after compaction is still recognised as the same message.
func Key(text string, turnIndex, round int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%d", text, turnIndex, round)))
	return hex.EncodeToString(sum[:])
}

// Read returns every entry, newest last. Broken lines are skipped: a ledger
// that a crash left half-written must still be readable.
func Read(path string) ([]Entry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, 16)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		decoded, parseErr := jsonx.Parse([]byte(line))
		if parseErr != nil {
			continue
		}
		entries = append(entries, fromJSON(decoded))
	}
	return entries, nil
}

// Append adds one entry, keeping the file append-only like the Node side.
func Append(path string, entry Entry) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	line, err := jsonx.Encode(entryJSON(entry))
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Write(append(line, '\n')); err != nil {
		return err
	}
	return nil
}

// FindByKey returns the entry with the given key.
func FindByKey(entries []Entry, key string) (Entry, bool) {
	for index := len(entries) - 1; index >= 0; index-- {
		if entries[index].Key == key {
			return entries[index], true
		}
	}
	return Entry{}, false
}

// Last returns the newest entry.
func Last(entries []Entry) (Entry, bool) {
	if len(entries) == 0 {
		return Entry{}, false
	}
	return entries[len(entries)-1], true
}

func fromJSON(value any) Entry {
	object, _ := jsonx.Object(value)
	return Entry{
		Key:         jsonx.String(object["key"]),
		ChatID:      jsonx.String(object["chatId"]),
		SessionID:   jsonx.String(object["sessionId"]),
		TurnIndex:   int(jsonx.Int(object["turnIndex"])),
		Round:       int(jsonx.Int(object["round"])),
		Text:        jsonx.String(object["text"]),
		Status:      jsonx.String(object["status"]),
		Answer:      jsonx.String(object["answer"]),
		DialogueURL: jsonx.String(object["dialogueUrl"]),
		SentAt:      jsonx.String(object["sentAt"]),
		AnsweredAt:  jsonx.String(object["answeredAt"]),
	}
}

func entryJSON(entry Entry) map[string]any {
	return map[string]any{
		"key":         entry.Key,
		"chatId":      entry.ChatID,
		"sessionId":   entry.SessionID,
		"turnIndex":   entry.TurnIndex,
		"round":       entry.Round,
		"text":        entry.Text,
		"status":      entry.Status,
		"answer":      entry.Answer,
		"dialogueUrl": entry.DialogueURL,
		"sentAt":      entry.SentAt,
		"answeredAt":  entry.AnsweredAt,
	}
}
