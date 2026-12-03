package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gooddy-acp/internal/jsonx"
)

func TestParseCallsFencedAndArray(t *testing.T) {
	calls, err := ParseCalls("before\n```gooddy-tools\n{\"tool\":\"read\",\"arguments\":{\"path\":\"a.go\"}}\n```\nafter")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].ID != "read" || calls[0].Arguments["path"] != "a.go" {
		t.Fatalf("calls = %v", calls)
	}
	calls, err = ParseCalls("```gooddy-tools\n[{\"tool\":\"read\",\"arguments\":{}},{\"name\":\"grep\",\"arguments\":{}}]\n```")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || calls[1].ID != "grep" {
		t.Fatalf("calls = %v", calls)
	}
}

func TestParseCallsRendered(t *testing.T) {
	text := "gooddy-tools\n{\"tool\":\"glob\",\"arguments\":{\"pattern\":\"*.go\"}}\n\nИспользуйте код с осторожностью."
	calls, err := ParseCalls(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].ID != "glob" {
		t.Fatalf("calls = %v", calls)
	}
}

func TestParseCallsRejectsBadPayloads(t *testing.T) {
	if _, err := ParseCalls("```gooddy-tools\n{broken\n```"); err == nil {
		t.Fatal("invalid JSON was accepted")
	}
	if _, err := ParseCalls("```gooddy-tools\n{\"arguments\":{}}\n```"); err == nil {
		t.Fatal("a call without a tool name was accepted")
	}
	if _, err := ParseCalls("```gooddy-tools\n{\"tool\":\"read\",\"arguments\":[]}\n```"); err == nil {
		t.Fatal("array arguments were accepted")
	}
}

func TestValidateArguments(t *testing.T) {
	tool := &Tool{Schema: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path":  map[string]any{"type": "string"},
			"limit": map[string]any{"type": "integer", "minimum": 1},
		},
		"required":             []any{"path"},
		"additionalProperties": false,
	}}
	cases := map[string]map[string]any{
		"arguments.path is required":           {},
		"arguments.extra is not allowed":       {"path": "a", "extra": 1},
		"arguments.path must be string":        {"path": 5},
		"arguments.limit is below the minimum": {"path": "a", "limit": 0},
	}
	for want, args := range cases {
		if got := ValidateArguments(tool, args); !strings.Contains(got, want) {
			t.Fatalf("ValidateArguments(%v) = %q, want %q", args, got, want)
		}
	}
	if got := ValidateArguments(tool, map[string]any{"path": "a", "limit": 3}); got != "" {
		t.Fatalf("valid arguments were rejected: %q", got)
	}
}

func TestManifestListsToolsAndGuidance(t *testing.T) {
	items := Basic(t.TempDir())
	manifest := Manifest(items, nil)
	if manifest["kind"] != "gooddy-tool-protocol" {
		t.Fatalf("kind = %v", manifest["kind"])
	}
	entries := manifest["tools"].([]any)
	if len(entries) != 6 {
		t.Fatalf("tools = %d", len(entries))
	}
	text := ManifestText(items, nil)
	if !strings.Contains(text, "gooddy-tool-protocol") || !strings.Contains(text, `"print_tree"`) {
		t.Fatalf("manifest text = %s", text)
	}
}

// TestManifestMatchesNode pins tool descriptions and schemas to a fixture
// produced by src/basic-tools.js and src/tools.js.
func TestManifestMatchesNode(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "basic-manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	reference, err := jsonx.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	ours := Manifest(Basic(t.TempDir()), nil)
	referenceJSON, err := jsonx.Encode(reference)
	if err != nil {
		t.Fatal(err)
	}
	oursJSON, err := jsonx.Encode(ours)
	if err != nil {
		t.Fatal(err)
	}
	if string(oursJSON) != string(referenceJSON) {
		t.Fatalf("manifest drifted from src/tools.js\nours:      %s\nreference: %s", oursJSON, referenceJSON)
	}
}

func TestFilterHidesFencedBlockAcrossChunks(t *testing.T) {
	filter := &ToolBlockFilter{}
	var output strings.Builder
	for _, chunk := range []string{"Before\n```good", "dy-tools\n{\"tool\":\"read\"}", "\n```\nAfter"} {
		output.WriteString(filter.Push(chunk))
	}
	output.WriteString(filter.Finish())
	if got := output.String(); got != "Before\nAfter" {
		t.Fatalf("output = %q", got)
	}
}

func TestFilterKeepsOrdinaryText(t *testing.T) {
	filter := &ToolBlockFilter{}
	var output strings.Builder
	text := strings.Repeat("ordinary answer text. ", 20)
	for index := 0; index < len(text); index += 17 {
		end := min(index+17, len(text))
		output.WriteString(filter.Push(text[index:end]))
	}
	output.WriteString(filter.Finish())
	if output.String() != text {
		t.Fatalf("output = %q, want %q", output.String(), text)
	}
}

func TestReadNumbersLinesAndPages(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "sample.txt")
	if err := os.WriteFile(file, []byte("one\ntwo\nthree\nfour\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tool := readTool(root)
	result, err := tool.Handler(context.Background(), map[string]any{"path": "sample.txt", "offset": 2, "limit": 2})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result.Text, "2: two\n3: three") {
		t.Fatalf("read = %q", result.Text)
	}
	if !strings.Contains(result.Text, "continue with offset=4") {
		t.Fatalf("read lost the paging hint: %q", result.Text)
	}
}

func TestReadRejectsDirectoryAndBinary(t *testing.T) {
	root := t.TempDir()
	if _, err := readTool(root).Handler(context.Background(), map[string]any{"path": "."}); err == nil {
		t.Fatal("a directory was read as a file")
	}
	if err := os.WriteFile(filepath.Join(root, "bin"), []byte{1, 0, 2}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readTool(root).Handler(context.Background(), map[string]any{"path": "bin"}); err == nil {
		t.Fatal("a binary file was read")
	}
}

func TestGlobMatchesAcrossFolders(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.go", filepath.Join("src", "b.go"), filepath.Join("src", "c.txt")} {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	result, err := globTool(root).Handler(context.Background(), map[string]any{"pattern": "**/*.go"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, "a.go") || !strings.Contains(result.Text, "src/b.go") || strings.Contains(result.Text, "c.txt") {
		t.Fatalf("glob = %q", result.Text)
	}
}

func TestGrepFindsAndLimits(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.bsl"), []byte("Процедура Тест()\n  Сообщить(\"тест\");\nКонецПроцедуры\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := grepTool(root).Handler(context.Background(), map[string]any{"pattern": "тест", "include": "*.bsl"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, "a.bsl:1:") || !strings.Contains(result.Text, "a.bsl:2:") {
		t.Fatalf("grep = %q", result.Text)
	}
}

func TestTreeShowsDirectoriesFirst(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := treeTool(root).Handler(context.Background(), map[string]any{"depth": 2})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(result.Text, "\n")
	if !strings.Contains(lines[0], "/") || !strings.Contains(lines[1], "src/") || !strings.Contains(lines[2], "README.md") {
		t.Fatalf("tree = %q", result.Text)
	}
}

func TestWriteCreatesParents(t *testing.T) {
	root := t.TempDir()
	result, err := writeTool(root).Handler(context.Background(), map[string]any{
		"path": "nested/out.txt", "content": "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, "Wrote 5 bytes") {
		t.Fatalf("write = %q", result.Text)
	}
	data, err := os.ReadFile(filepath.Join(root, "nested", "out.txt"))
	if err != nil || string(data) != "hello" {
		t.Fatalf("file = %q, %v", data, err)
	}
}

func TestResolvePathExpandsHomeAndKeepsAbsolute(t *testing.T) {
	root := filepath.Join("C:", "work")
	if got := resolvePath(root, "src/a.go", ""); got != filepath.Join(root, "src", "a.go") {
		t.Fatalf("relative path = %q", got)
	}
	absolute := `C:\other\file.go`
	if got := resolvePath(root, absolute, ""); got != absolute {
		t.Fatalf("absolute path = %q", got)
	}
}
