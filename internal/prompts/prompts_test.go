package prompts

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gooddy-acp/internal/jsonx"
)

func TestDefaultKeepsReferenceText(t *testing.T) {
	set := Default()
	manifest := set.Child("toolManifest")
	if manifest.Text("rulesTitle") != "STRICT RULES:" {
		t.Fatalf("rulesTitle = %q", manifest.Text("rulesTitle"))
	}
	guidance := manifest.Child("guidance")
	for _, id := range []string{"read", "glob", "grep", "print_tree", "write", "run_command", "memory", "plan", "question"} {
		if guidance.Text(id) == "" {
			t.Fatalf("guidance for %s is empty", id)
		}
	}
	if !strings.Contains(set.Text("toolResults"), "gooddy-tool-results") {
		t.Fatalf("toolResults = %q", set.Text("toolResults"))
	}
}

// TestDefaultsMatchNode pins the Go defaults to a fixture dumped from
// src/prompts.js, so an edit on either side fails loudly.
func TestDefaultsMatchNode(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "default-prompts.json"))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := jsonx.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	reference, err := jsonx.Object(parsed)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(map[string]any(Default()), reference) {
		t.Fatalf("Go defaults drifted from src/prompts.js: %s", firstDifference(map[string]any(Default()), reference, "prompts"))
	}
}

func firstDifference(left, right any, path string) string {
	if !reflect.DeepEqual(left, right) {
		leftObject, leftOK := left.(map[string]any)
		rightObject, rightOK := right.(map[string]any)
		if leftOK && rightOK {
			for key, value := range leftObject {
				if message := firstDifference(value, rightObject[key], path+"."+key); message != "" {
					return message
				}
			}
			for key := range rightObject {
				if _, present := leftObject[key]; !present {
					return path + "." + key + " is missing"
				}
			}
			return path + " differs"
		}
		return path + " differs"
	}
	return ""
}

func TestReadMergesUserFile(t *testing.T) {
	directory := t.TempDir()
	file := filepath.Join(directory, "prompts.json")
	if err := os.WriteFile(file, []byte(`{"prompts":{"toolManifest":{"header":"custom"},"toolResults":"next"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	set := Read(file)
	if got := set.Child("toolManifest").Text("header"); got != "custom" {
		t.Fatalf("header = %q", got)
	}
	if got := set.Text("toolResults"); got != "next" {
		t.Fatalf("toolResults = %q", got)
	}
	// Untouched keys keep their defaults.
	if got := set.Child("toolManifest").Text("rulesTitle"); got != "STRICT RULES:" {
		t.Fatalf("rulesTitle = %q", got)
	}
}

func TestReadFallsBackOnBrokenFile(t *testing.T) {
	directory := t.TempDir()
	file := filepath.Join(directory, "prompts.json")
	if err := os.WriteFile(file, []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Read(file).Text("toolResults"); got != Default().Text("toolResults") {
		t.Fatalf("toolResults = %q", got)
	}
}

func TestEnsureWritesDefaultsOnce(t *testing.T) {
	file := filepath.Join(t.TempDir(), "nested", "prompts.json")
	written, err := Ensure(file)
	if err != nil || !written {
		t.Fatalf("Ensure = %v, %v", written, err)
	}
	again, err := Ensure(file)
	if err != nil || again {
		t.Fatalf("second Ensure = %v, %v", again, err)
	}
	if got := Read(file).Child("toolManifest").Text("header"); got != Default().Child("toolManifest").Text("header") {
		t.Fatalf("round trip header = %q", got)
	}
}

func TestRenderFillsKnownPlaceholdersOnly(t *testing.T) {
	got := Render("round {round}: {missing}", map[string]any{"round": 2})
	if got != "round 2: {missing}" {
		t.Fatalf("Render = %q", got)
	}
}
