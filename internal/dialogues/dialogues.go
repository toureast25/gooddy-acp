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
	// CreatedAt and Cwd let a later compaction recognise the thread it replaced:
	// the compacted transcript of one Coddy chat arrives in a fresh ACP session
	// of the same workspace, and that chat's old thread must not be reopened.
	CreatedAt string
	Cwd       string
	// ChatStart is the first user message of the Coddy chat the thread belongs
	// to. It survives compaction handoffs, where the ACP session and the first
	// message of the turn change while the chat stays the same.
	ChatStart string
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
	return SaveWithCwd(file, sessionID, threadURL, title, "")
}

// SaveWithCwd is Save with the workspace of the session, which is what a
// compaction handoff uses to find the binding it replaces.
func SaveWithCwd(file, sessionID, threadURL, title, cwd string) (bool, string, error) {
	return SaveBinding(file, Entry{SessionID: sessionID, URL: threadURL, Title: title, Cwd: cwd})
}

// SaveBinding writes one binding as it is given. CreatedAt of an existing entry
// is kept, so the file still shows when the chat's binding first appeared.
func SaveBinding(file string, entry Entry) (bool, string, error) {
	sessionID := entry.SessionID
	id := strings.TrimSpace(sessionID)
	normalized := NormalizeURL(entry.URL)
	if id == "" || normalized == "" {
		return false, "", nil
	}
	sessions := read(file)
	for otherID, entry := range sessions {
		if otherID != id && NormalizeURL(entry.URL) == normalized {
			return false, otherID, nil
		}
	}
	createdAt := time.Now().UTC().Format(time.RFC3339)
	if previous, ok := sessions[id]; ok && previous.CreatedAt != "" {
		createdAt = previous.CreatedAt
	}
	sessions[id] = Entry{
		URL:       normalized,
		Title:     trimTitle(entry.Title),
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		CreatedAt: createdAt,
		Cwd:       strings.TrimSpace(entry.Cwd),
		ChatStart: strings.TrimSpace(entry.ChatStart),
	}
	if err := write(file, sessions); err != nil {
		return false, "", err
	}
	return true, "", nil
}

// Delete removes one binding.
func Delete(file, sessionID string) (bool, error) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return false, nil
	}
	sessions := read(file)
	if _, ok := sessions[id]; !ok {
		return false, nil
	}
	delete(sessions, id)
	if err := write(file, sessions); err != nil {
		return false, err
	}
	return true, nil
}

// Supersede deletes the binding a context compaction has replaced.
//
// Coddy sends the compacted transcript of one chat as the first prompt of a
// fresh ACP session, so the chat's previous Google thread is bound to a session
// that is gone. The transcript opens with the chat's first user message, which
// is the title that binding was saved with, so the match is exact. Without that
// title the newest binding of the same workspace inside the window is taken;
// anything still ambiguous is left alone and reported instead of guessing,
// because deleting a neighbouring chat's thread loses its dialogue.
//
// removed is the id whose binding was deleted, ambiguous lists the candidates
// that were not touched.
func Supersede(file, keepSessionID, cwd, firstMessage string, window time.Duration, now time.Time) (removed string, ambiguous []string, err error) {
	keep := strings.TrimSpace(keepSessionID)
	workspace := normalizeDir(cwd)
	if workspace == "" {
		return "", nil, nil
	}
	if window <= 0 {
		window = 30 * time.Minute
	}
	if now.IsZero() {
		now = time.Now()
	}
	sessions := read(file)
	wanted := normalizeTitle(firstMessage)

	candidates := make([]Entry, 0, 4)
	for id, entry := range sessions {
		if id == keep || normalizeDir(entry.Cwd) != workspace {
			continue
		}
		updated, parseErr := time.Parse(time.RFC3339, entry.UpdatedAt)
		if parseErr != nil {
			continue
		}
		age := now.Sub(updated)
		if age < 0 || age > window {
			continue
		}
		entry.SessionID = id
		candidates = append(candidates, entry)
	}
	sort.Slice(candidates, func(left, right int) bool {
		return candidates[left].UpdatedAt > candidates[right].UpdatedAt
	})
	if len(candidates) == 0 {
		return "", nil, nil
	}

	match := -1
	if wanted != "" {
		for index, entry := range candidates {
			start := entry.ChatStart
			if strings.TrimSpace(start) == "" {
				start = entry.Title
			}
			if normalizeTitle(start) == wanted {
				if match >= 0 {
					match = -2
					break
				}
				match = index
			}
		}
	}
	if match == -2 {
		return "", idsOf(candidates), nil
	}
	if match < 0 {
		if len(candidates) > 1 {
			return "", idsOf(candidates), nil
		}
		match = 0
	}
	id := candidates[match].SessionID
	delete(sessions, id)
	if err := write(file, sessions); err != nil {
		return "", nil, err
	}
	return id, nil, nil
}

func idsOf(entries []Entry) []string {
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.SessionID)
	}
	return ids
}

func normalizeDir(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	return strings.ToLower(filepath.Clean(trimmed))
}

func normalizeTitle(value string) string {
	return strings.Join(strings.Fields(strings.ToLower(value)), " ")
}

// FindByChatStart returns the newest binding of the chat with this first
// message. A Coddy chat reopened from history arrives as a fresh ACP session
// with no binding of its own; the first message is what ties it back to the
// Google thread it was talking to.
func FindByChatStart(file, cwd, firstMessage string) (Entry, bool) {
	wanted := normalizeTitle(firstMessage)
	if wanted == "" {
		return Entry{}, false
	}
	workspace := normalizeDir(cwd)
	for _, entry := range List(file) {
		if workspace != "" && normalizeDir(entry.Cwd) != workspace {
			continue
		}
		start := entry.ChatStart
		if strings.TrimSpace(start) == "" {
			start = entry.Title
		}
		if normalizeTitle(start) == wanted {
			return entry, true
		}
	}
	return Entry{}, false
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
				CreatedAt: jsonx.String(entry["createdAt"]),
				Cwd:       jsonx.String(entry["cwd"]),
				ChatStart: jsonx.String(entry["chatStart"]),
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
		record := map[string]any{
			"url":       entry.URL,
			"title":     entry.Title,
			"updatedAt": entry.UpdatedAt,
		}
		if entry.CreatedAt != "" {
			record["createdAt"] = entry.CreatedAt
		}
		if entry.Cwd != "" {
			record["cwd"] = entry.Cwd
		}
		if entry.ChatStart != "" {
			record["chatStart"] = entry.ChatStart
		}
		stored[id] = record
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
