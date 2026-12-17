// Package dialogues binds a Coddy session to the Google AI Mode thread it talks
// to. The binding is what lets the provider reopen the same conversation after
// an idle tab close or a restart of Coddy, instead of silently starting a new
// one. The file format matches src/sessions.js, so the bindings written by the
// Node provider keep working.
package dialogues

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gooddy-acp/internal/jsonx"
)

// Entry is one saved binding.
type Entry struct {
	SessionID string
	URL       string
	Title     string
	UpdatedAt string
}

// Path is where the bindings live: the same file the Node provider used.
func Path(home string) string {
	if strings.TrimSpace(home) == "" {
		home = "."
	}
	return filepath.Join(home, "gooddy-sessions.json")
}

// NormalizeURL keeps only a Google AI Mode address: anything else would send the
// next prompt into an ordinary search instead of the saved conversation.
func NormalizeURL(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	if parsed.User != nil {
		return ""
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "google.com" && !strings.HasSuffix(host, ".google.com") {
		return ""
	}
	if parsed.Path != "/aimode" && parsed.Query().Get("udm") != "50" {
		return ""
	}
	parsed.Fragment = ""
	return parsed.String()
}

// Load returns the binding of one Coddy session.
func Load(file, sessionID string) (Entry, bool) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return Entry{}, false
	}
	sessions := read(file)
	entry, ok := sessions[id]
	if !ok || entry.URL == "" {
		return Entry{}, false
	}
	entry.SessionID = id
	return entry, true
}

// Save binds a session to a thread. A thread belongs to one session only: when
// another session already holds it, the existing binding wins and its id is
// returned so the caller can say why nothing was written.
func Save(file, sessionID, threadURL, title string) (bool, string, error) {
	id := strings.TrimSpace(sessionID)
	normalized := NormalizeURL(threadURL)
	if id == "" || normalized == "" {
		return false, "", nil
	}
	sessions := read(file)
	for otherID, entry := range sessions {
		if otherID != id && NormalizeURL(entry.URL) == normalized {
			return false, otherID, nil
		}
	}
	sessions[id] = Entry{
		URL:       normalized,
		Title:     trimTitle(title),
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if err := write(file, sessions); err != nil {
		return false, "", err
	}
	return true, "", nil
}

// List returns every binding, newest first.
func List(file string) []Entry {
	sessions := read(file)
	entries := make([]Entry, 0, len(sessions))
	for id, entry := range sessions {
		if entry.URL == "" {
			continue
		}
		entry.SessionID = id
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(left, right int) bool {
		return entries[left].UpdatedAt > entries[right].UpdatedAt
	})
	return entries
}

// read loads the store, tolerating both the current object format and the older
// "session id to URL" map. A broken file is treated as empty: a provider that
// cannot parse its bindings must still start.
func read(file string) map[string]Entry {
	sessions := make(map[string]Entry)
	data, err := os.ReadFile(file)
	if err != nil {
		return sessions
	}
	parsed, err := jsonx.Parse(data)
	if err != nil {
		return sessions
	}
	object, err := jsonx.Object(parsed)
	if err != nil {
		return sessions
	}
	if stored, ok := object["sessions"].(map[string]any); ok {
		for id, value := range stored {
			entry, objectErr := jsonx.Object(value)
			if objectErr != nil {
				continue
			}
			sessions[id] = Entry{
				URL:       NormalizeURL(jsonx.String(entry["url"])),
				Title:     jsonx.String(entry["title"]),
				UpdatedAt: jsonx.String(entry["updatedAt"]),
			}
		}
		return sessions
	}
	for id, value := range object {
		// The legacy store is a bare map of session id to URL.
		if threadURL := NormalizeURL(jsonx.String(value)); threadURL != "" {
			sessions[id] = Entry{URL: threadURL}
		}
	}
	return sessions
}

// write replaces the store atomically: a half-written file would lose every
// binding at once.
func write(file string, sessions map[string]Entry) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	stored := make(map[string]any, len(sessions))
	for id, entry := range sessions {
		stored[id] = map[string]any{
			"url":       entry.URL,
			"title":     entry.Title,
			"updatedAt": entry.UpdatedAt,
		}
	}
	payload, err := jsonx.EncodeIndent(map[string]any{"version": 1, "sessions": stored}, "  ")
	if err != nil {
		return err
	}
	temporary := fmt.Sprintf("%s.tmp-%d", file, time.Now().UnixNano())
	if err := os.WriteFile(temporary, append(payload, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(temporary, file); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}

func trimTitle(value string) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) > 200 {
		return string(runes[:200])
	}
	return string(runes)
}
