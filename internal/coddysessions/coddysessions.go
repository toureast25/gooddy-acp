// Package coddysessions finds the Coddy session a provider session belongs to
// and reads or rewrites the transcript Coddy keeps for it. A chat reopened from
// history arrives as a fresh ACP session with no binding of its own, so the
// provider recognises the chat by its workspace and restores its messages from
// the Google dialogue the chat was talking to.
package coddysessions

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gooddy-acp/internal/jsonx"
)

// recentWindow bounds how old a session may be to count as the chat just
// reopened: an old chat of the same folder must not be restored by accident.
const recentWindow = 5 * time.Minute

// BaseURL is the address of Coddy's local HTTP API.
func BaseURL() string {
	if value := strings.TrimSpace(os.Getenv("GOODDY_CODDY_URL")); value != "" {
		return strings.TrimRight(value, "/")
	}
	if port := strings.TrimSpace(os.Getenv("CODDY_HTTP_PORT")); port != "" {
		return "http://127.0.0.1:" + port
	}
	return "http://127.0.0.1:12345"
}

// Token is the bearer token Coddy asks for, when one is set.
func Token() string {
	return strings.TrimSpace(os.Getenv("CODDY_HTTP_TOKEN"))
}

// Row is the part of a Coddy session listing this package needs.
type Row struct {
	ID         string
	Model      string
	UpdatedAt  string
	TurnActive bool
}

// Resolve returns the id of the Coddy session working in this folder: the one
// Coddy named in CODDY_SESSION_ID, otherwise the session Coddy's own API reports
// with a running turn, else the newest one of the last minutes that talks to
// this provider's model.
func Resolve(baseURL, token, cwd string) (string, error) {
	if id := strings.TrimSpace(os.Getenv("CODDY_SESSION_ID")); id != "" {
		return id, nil
	}
	rows, err := list(baseURL, token, cwd)
	if err != nil {
		return "", err
	}
	now := time.Now()
	pick := func(want func(Row) bool, recent bool) string {
		candidates := make([]Row, 0, len(rows))
		for _, row := range rows {
			if row.ID == "" || !want(row) {
				continue
			}
			if recent && now.Sub(updatedAt(row)) > recentWindow {
				continue
			}
			candidates = append(candidates, row)
		}
		if len(candidates) == 0 {
			return ""
		}
		sort.Slice(candidates, func(left, right int) bool {
			return updatedAt(candidates[left]).After(updatedAt(candidates[right]))
		})
		return candidates[0].ID
	}
	gooddy := func(row Row) bool { return strings.HasPrefix(row.Model, "gooddy/") }
	if id := pick(func(row Row) bool { return row.TurnActive && gooddy(row) }, false); id != "" {
		return id, nil
	}
	if id := pick(func(row Row) bool { return row.TurnActive }, false); id != "" {
		return id, nil
	}
	if id := pick(func(row Row) bool { return gooddy(row) || row.Model == "" }, true); id != "" {
		return id, nil
	}
	return pick(func(Row) bool { return true }, true), nil
}

func list(baseURL, token, cwd string) ([]Row, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return nil, fmt.Errorf("Coddy API address is unknown")
	}
	address := base + "/coddy/sessions"
	query := url.Values{}
	query.Set("limit", "20")
	query.Set("include_activity", "true")
	query.Set("sort", "updated")
	query.Set("order", "desc")
	if strings.TrimSpace(cwd) != "" {
		query.Set("cwd", cwd)
	}
	address += "?" + query.Encode()
	request, err := http.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("accept", "application/json")
	if strings.TrimSpace(token) != "" {
		request.Header.Set("authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 4 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Coddy session list answered HTTP %d", response.StatusCode)
	}
	var payload struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		return nil, err
	}
	rows := make([]Row, 0, len(payload.Sessions))
	for _, item := range payload.Sessions {
		rows = append(rows, Row{
			ID:         jsonx.String(item["id"]),
			Model:      jsonx.String(item["model"]),
			UpdatedAt:  jsonx.String(item["updatedAt"]),
			TurnActive: jsonx.Bool(item["turnActive"]),
		})
	}
	return rows, nil
}

func updatedAt(row Row) time.Time {
	value, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(row.UpdatedAt))
	if err != nil {
		return time.Time{}
	}
	return value
}

// Bundle is the path of the messages file of one Coddy session.
func Bundle(home, sessionID string) string {
	return filepath.Join(home, "sessions", sessionID, "messages.json")
}

// Transcript is the Coddy transcript file: the message rows the model sees.
// Every row stays a raw object, so fields this package does not touch survive
// the rewrite.
type Transcript struct {
	Version  int
	Messages []map[string]any
	extra    map[string]any
}

// Read loads the transcript of one Coddy session.
func Read(path string) (Transcript, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Transcript{}, err
	}
	parsed, err := jsonx.Parse(data)
	if err != nil {
		return Transcript{}, err
	}
	object, err := jsonx.Object(parsed)
	if err != nil {
		return Transcript{}, err
	}
	rows, _ := object["messages"].([]any)
	transcript := Transcript{Version: int(jsonx.Int(object["version"])), extra: map[string]any{}}
	for key, value := range object {
		if key == "messages" {
			continue
		}
		transcript.extra[key] = value
	}
	for _, row := range rows {
		message, objectErr := jsonx.Object(row)
		if objectErr != nil {
			continue
		}
		transcript.Messages = append(transcript.Messages, message)
	}
	return transcript, nil
}

// Write replaces the transcript atomically: Coddy reads this file, and a
// half-written one would lose the whole chat.
func (t Transcript) Write(path string) error {
	stored := make(map[string]any, len(t.extra)+2)
	for key, value := range t.extra {
		stored[key] = value
	}
	version := t.Version
	if version <= 0 {
		version = 1
	}
	stored["version"] = version
	rows := make([]any, 0, len(t.Messages))
	for _, message := range t.Messages {
		rows = append(rows, message)
	}
	stored["messages"] = rows
	payload, err := jsonx.EncodeIndent(stored, "  ")
	if err != nil {
		return err
	}
	// Coddy escapes the HTML characters when it writes the file itself.
	payload = []byte(strings.NewReplacer("<", `\u003c`, ">", `\u003e`, "&", `\u0026`).Replace(string(payload)))
	temporary := fmt.Sprintf("%s.tmp-%d", path, time.Now().UnixNano())
	if err := os.WriteFile(temporary, append(payload, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}

// FirstUser is the text of the first message the person wrote: its first line
// is what Coddy names the chat with and what its Google thread binding carries.
func (t Transcript) FirstUser() string {
	for _, message := range t.Messages {
		if jsonx.String(message["role"]) != "user" {
			continue
		}
		content := jsonx.String(message["content"])
		if strings.TrimSpace(content) != "" {
			return content
		}
	}
	return ""
}
