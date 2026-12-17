package dialogues

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestDeleteRemovesOneBinding(t *testing.T) {
	file := filepath.Join(t.TempDir(), "gooddy-sessions.json")
	first := "https://www.google.com/search?q=one&udm=50&mtid=a&mstk=b"
	second := "https://www.google.com/search?q=two&udm=50&mtid=c&mstk=d"
	for id, thread := range map[string]string{"sess_a": first, "sess_b": second} {
		if saved, _, err := Save(file, id, thread, "вопрос"); err != nil || !saved {
			t.Fatalf("seed %s: %t %v", id, saved, err)
		}
	}
	removed, err := Delete(file, "sess_a")
	if err != nil || !removed {
		t.Fatalf("Delete = %t %v", removed, err)
	}
	if _, ok := Load(file, "sess_a"); ok {
		t.Fatal("the deleted binding is still there")
	}
	if _, ok := Load(file, "sess_b"); !ok {
		t.Fatal("the neighbouring binding was deleted too")
	}
	if again, err := Delete(file, "sess_a"); err != nil || again {
		t.Fatalf("Delete of a missing binding = %t %v", again, err)
	}
}

// A compaction hands the chat's transcript to a fresh ACP session. The thread
// of the session Coddy abandoned must go, and it is found by the title the
// chat's first message gave it.
func TestSupersedeDeletesTheReplacedThreadOfTheSameChat(t *testing.T) {
	file := filepath.Join(t.TempDir(), "gooddy-sessions.json")
	old := "https://www.google.com/search?q=old&udm=50&mtid=a&mstk=b"
	neighbour := "https://www.google.com/search?q=other&udm=50&mtid=c&mstk=d"
	if saved, _, err := SaveWithCwd(file, "sess_old", old, "починить сборку", `C:\work\project`); err != nil || !saved {
		t.Fatalf("seed old: %t %v", saved, err)
	}
	if saved, _, err := SaveWithCwd(file, "sess_neighbour", neighbour, "другой чат", `C:\work\project`); err != nil || !saved {
		t.Fatalf("seed neighbour: %t %v", saved, err)
	}

	removed, ambiguous, err := Supersede(file, "sess_new", `c:\work\project`, "починить сборку", 30*time.Minute, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if removed != "sess_old" || len(ambiguous) != 0 {
		t.Fatalf("removed=%q ambiguous=%v", removed, ambiguous)
	}
	if _, ok := Load(file, "sess_old"); ok {
		t.Fatal("the replaced thread is still bound")
	}
	if _, ok := Load(file, "sess_neighbour"); !ok {
		t.Fatal("a thread of another chat in the same workspace was deleted")
	}
}

// Two chats of one workspace with unclear titles must not cost one of them its
// thread: nothing is deleted and the candidates are reported.
func TestSupersedeLeavesAmbiguousBindingsAlone(t *testing.T) {
	file := filepath.Join(t.TempDir(), "gooddy-sessions.json")
	threads := map[string]string{
		"sess_one":   "https://www.google.com/search?q=one&udm=50&mtid=a&mstk=b",
		"sess_two":   "https://www.google.com/search?q=two&udm=50&mtid=c&mstk=d",
	}
	for id, thread := range threads {
		if saved, _, err := SaveWithCwd(file, id, thread, "вопрос", `C:\work\project`); err != nil || !saved {
			t.Fatalf("seed %s: %t %v", id, saved, err)
		}
	}
	removed, ambiguous, err := Supersede(file, "sess_new", `C:\work\project`, "совсем другое начало", 30*time.Minute, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if removed != "" || len(ambiguous) != 2 {
		t.Fatalf("removed=%q ambiguous=%v", removed, ambiguous)
	}
	if entries := List(file); len(entries) != 2 {
		t.Fatalf("bindings were deleted: %v", entries)
	}
}

// A binding older than the handoff window belongs to a chat nobody compacts
// right now.
func TestSupersedeIgnoresOldBindings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "gooddy-sessions.json")
	if saved, _, err := SaveWithCwd(file, "sess_old", "https://www.google.com/search?q=old&udm=50&mtid=a&mstk=b", "починить сборку", `C:\work\project`); err != nil || !saved {
		t.Fatalf("seed old: %t %v", saved, err)
	}
	removed, ambiguous, err := Supersede(file, "sess_new", `C:\work\project`, "починить сборку", 30*time.Minute, time.Now().Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if removed != "" || len(ambiguous) != 0 {
		t.Fatalf("removed=%q ambiguous=%v", removed, ambiguous)
	}
	if _, ok := Load(file, "sess_old"); !ok {
		t.Fatal("a binding outside the window was deleted")
	}
}
