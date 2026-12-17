package dialogues

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeURL(t *testing.T) {
	accepted := []string{
		"https://www.google.com/search?q=hi&udm=50&mtid=abc&mstk=def",
		"https://www.google.com/aimode?udm=50&nfpr=1",
		"https://google.com/search?udm=50&q=x#fragment",
	}
	for _, value := range accepted {
		if NormalizeURL(value) == "" {
			t.Fatalf("NormalizeURL(%q) = empty, want the address", value)
		}
	}
	if got := NormalizeURL("https://www.google.com/search?udm=50&q=x#fragment"); strings.Contains(got, "#") {
		t.Fatalf("the fragment must be dropped: %q", got)
	}
	rejected := []string{
		"https://www.google.com/search?q=hi",
		"https://example.com/search?udm=50",
		"ftp://www.google.com/aimode",
		"https://user:pass@www.google.com/search?udm=50",
		"",
		"not a url",
	}
	for _, value := range rejected {
		if got := NormalizeURL(value); got != "" {
			t.Fatalf("NormalizeURL(%q) = %q, want empty", value, got)
		}
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	directory := t.TempDir()
	file := filepath.Join(directory, "gooddy-sessions.json")
	thread := "https://www.google.com/search?q=hi&udm=50&mtid=abc&mstk=def"

	saved, conflict, err := Save(file, "sess_a", thread, "первый вопрос")
	if err != nil || !saved || conflict != "" {
		t.Fatalf("Save = %t %q %v", saved, conflict, err)
	}
	entry, ok := Load(file, "sess_a")
	if !ok {
		t.Fatal("the binding was not loaded")
	}
	if entry.URL != thread {
		t.Fatalf("url = %q, want %q", entry.URL, thread)
	}
	if entry.Title != "первый вопрос" {
		t.Fatalf("title = %q", entry.Title)
	}
	if entry.UpdatedAt == "" {
		t.Fatal("updatedAt is empty")
	}
	if _, ok := Load(file, "sess_unknown"); ok {
		t.Fatal("an unknown session must not resolve")
	}

	entries := List(file)
	if len(entries) != 1 || entries[0].SessionID != "sess_a" {
		t.Fatalf("list = %v", entries)
	}
	leftovers, err := filepath.Glob(filepath.Join(directory, "*.tmp-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("temporary files were left behind: %v", leftovers)
	}
}

// One thread belongs to one Coddy session: a second session claiming it must not
// steal the binding.
func TestSaveKeepsOneSessionPerThread(t *testing.T) {
	file := filepath.Join(t.TempDir(), "gooddy-sessions.json")
	thread := "https://www.google.com/search?q=hi&udm=50&mtid=abc&mstk=def"
	if saved, _, err := Save(file, "sess_a", thread, "первый"); err != nil || !saved {
		t.Fatalf("first save: %t %v", saved, err)
	}
	saved, conflict, err := Save(file, "sess_b", thread, "второй")
	if err != nil {
		t.Fatal(err)
	}
	if saved || conflict != "sess_a" {
		t.Fatalf("Save = %t %q, want a conflict with sess_a", saved, conflict)
	}
	if _, ok := Load(file, "sess_b"); ok {
		t.Fatal("the second session must not be bound")
	}
}

func TestReadAcceptsLegacyMap(t *testing.T) {
	file := filepath.Join(t.TempDir(), "gooddy-sessions.json")
	legacy := `{"sess_old":"https://www.google.com/search?q=hi&udm=50"}`
	if err := os.WriteFile(file, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	entry, ok := Load(file, "sess_old")
	if !ok || entry.URL == "" {
		t.Fatalf("the legacy binding was not read: %v %t", entry, ok)
	}
}

func TestBrokenFileIsTreatedAsEmpty(t *testing.T) {
	file := filepath.Join(t.TempDir(), "gooddy-sessions.json")
	if err := os.WriteFile(file, []byte("not json at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	if entries := List(file); len(entries) != 0 {
		t.Fatalf("list = %v", entries)
	}
	if _, ok := Load(file, "sess_a"); ok {
		t.Fatal("a broken store must not resolve a session")
	}
}
