package ledger

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAppendAndReadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gooddy", "message-ledger.jsonl")
	first := Entry{
		Key:         "k1",
		SessionID:   "s1",
		TurnIndex:   1,
		Text:        "привет",
		Status:      "sent",
		DialogueURL: "https://www.google.com/aimode?q=1",
	}
	if err := Append(path, first); err != nil {
		t.Fatalf("append: %v", err)
	}
	second := Entry{Key: "k1", SessionID: "s1", TurnIndex: 1, Status: "answered", Answer: "ok"}
	if err := Append(path, second); err != nil {
		t.Fatalf("append: %v", err)
	}

	entries, err := Read(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	last, found := Last(entries)
	if !found || last.Status != "answered" || last.Answer != "ok" {
		t.Fatalf("last = %+v", last)
	}
	selected, found := FindByKey(entries, "k1")
	// FindByKey answers with the newest entry of that key, which is the answered
	// one; the sent text stays in the first entry.
	if !found || selected.Status != "answered" {
		t.Fatalf("found = %+v", selected)
	}
	if entries[0].Text != "привет" || entries[0].DialogueURL == "" {
		t.Fatalf("first entry = %+v", entries[0])
	}
	if _, found := FindByKey(entries, "missing"); found {
		t.Fatal("an unknown key must not be found")
	}
}

func TestReadSkipsBrokenLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "message-ledger.jsonl")
	content := "{\"key\":\"a\",\"status\":\"sent\"}\nnot json at all\n{\"key\":\"b\",\"status\":\"answered\"}\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	entries, err := Read(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	if entries[0].Key != "a" || entries[1].Key != "b" {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestReadReportsAMissingFile(t *testing.T) {
	if _, err := Read(filepath.Join(t.TempDir(), "missing.jsonl")); err == nil {
		t.Fatal("a missing ledger must be reported")
	}
}

// The ledger key must survive compaction: it is built from the user's message
// and the turn numbers, never from the request document.
func TestKeyDependsOnTheMessageNotTheDocument(t *testing.T) {
	first := Key("прочитай файл", 3, 0)
	if first != Key("прочитай файл", 3, 0) {
		t.Fatal("the same message must produce the same key")
	}
	if len(first) != 64 {
		t.Fatalf("key length = %d, want a sha256 hex", len(first))
	}
	if Key("прочитай файл", 4, 0) == first {
		t.Fatal("a different turn must produce a different key")
	}
	if Key("прочитай файл", 3, 1) == first {
		t.Fatal("a different round must produce a different key")
	}
	if Key("другой текст", 3, 0) == first {
		t.Fatal("a different message must produce a different key")
	}
}
