package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gooddy-acp/internal/jsonx"
)

// The request document must describe the workspace of the session, not the
// directory the provider process happens to run in: Coddy launches gooddy.exe
// from its own folder and sends the real workspace in session/new.
func TestRequestDocumentCarriesSessionFolder(t *testing.T) {
	driver := &fakeDriver{answer: "ok"}
	agent, _ := newAgent(t, &fakeFactory{driver: driver})
	sessionDir := t.TempDir()
	processDir := t.TempDir()
	t.Chdir(processDir)

	sessionID := newSessionAt(t, agent, sessionDir)
	if _, err := agent.Request(context.Background(), "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []any{map[string]any{"type": "text", "text": "в какой папке мы находимся?"}},
	}); err != nil {
		t.Fatal(err)
	}
	request := findAttachment(driver.attachments[0], "gooddy-request.json")
	if request == nil {
		t.Fatalf("no request document: %v", attachmentNames(driver.attachments[0]))
	}
	document, err := jsonx.Parse(request.Data)
	if err != nil {
		t.Fatalf("parse the request: %v", err)
	}
	context := jsonx.String(jsonx.Field(document, "context"))
	if !strings.Contains(context, filepath.Clean(sessionDir)) {
		t.Fatalf("the context does not carry the session folder: %q", context)
	}
	if !strings.Contains(context, filepath.Base(sessionDir)) {
		t.Fatalf("the context does not carry the project name: %q", context)
	}
	if strings.Contains(context, filepath.Clean(processDir)) {
		t.Fatalf("the context still carries the process folder: %q", context)
	}
}

func TestWorkspaceFolder(t *testing.T) {
	current, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, cwd := range []string{"", "   "} {
		if got := workspaceFolder(cwd); got != filepath.Clean(current) {
			t.Fatalf("workspaceFolder(%q) = %q, want the process folder %q", cwd, got, filepath.Clean(current))
		}
	}

	directory := t.TempDir()
	t.Chdir(directory)
	absolute, err := filepath.Abs(directory)
	if err != nil {
		t.Fatal(err)
	}
	if got := workspaceFolder("."); got != filepath.Clean(absolute) {
		t.Fatalf("a relative cwd must become absolute: %q, want %q", got, filepath.Clean(absolute))
	}
	if got := workspaceFolder(absolute + string(filepath.Separator)); got != filepath.Clean(absolute) {
		t.Fatalf("a trailing separator must be dropped: %q", got)
	}
	if got := workspaceFolder(absolute); filepath.Base(got) == "" || filepath.Base(got) == "." {
		t.Fatalf("the project name must never be empty: %q", got)
	}
}
