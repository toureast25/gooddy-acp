package coddysetup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testOptions() Options {
	return Options{
		Command:   "C:/Users/test/gooddy-acp/dist/gooddy.exe",
		Args:      []string{"acp"},
		CoddyHome: "C:/Users/test/.coddy",
	}
}

const sourceWithQoder = `providers:
  - name: qoder
    type: acp
    acp:
      command: qoder

agent:
  model: qoder/auto

models:
  - model: qoder/auto
`

func TestApplyAddsTheProviderAndTheModel(t *testing.T) {
	result, err := Apply("providers:\n\nmodels:\n", testOptions())
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !result.ProviderSet || !result.ModelSet {
		t.Fatalf("nothing was written: %+v", result)
	}
	for _, want := range []string{
		"  - name: gooddy",
		"    type: acp",
		`      command: "C:/Users/test/gooddy-acp/dist/gooddy.exe"`,
		"      args:\n        - \"acp\"",
		`        CODDY_HOME: "C:/Users/test/.coddy"`,
		"      modes:\n        plan: plan\n        ask: ask",
		"      permissions: ask",
		"      process: shared",
		"      idle_timeout_ms: 0",
		"  - model: gooddy/google-ai-mode",
		"    image_generation: false",
	} {
		if !strings.Contains(result.Source, want) {
			t.Fatalf("missing %q in:\n%s", want, result.Source)
		}
	}
}

func TestApplyKeepsOtherProvidersAndModels(t *testing.T) {
	result, err := Apply(sourceWithQoder, testOptions())
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !strings.Contains(result.Source, "  - name: qoder\n    type: acp") {
		t.Fatalf("the qoder provider is gone:\n%s", result.Source)
	}
	if !strings.Contains(result.Source, "  - model: qoder/auto") {
		t.Fatalf("the qoder model is gone:\n%s", result.Source)
	}
	if got := strings.Count(result.Source, "  - name: gooddy\n"); got != 1 {
		t.Fatalf("gooddy provider appears %d times", got)
	}
	if got := strings.Count(result.Source, "  - model: gooddy/google-ai-mode"); got != 1 {
		t.Fatalf("gooddy model appears %d times", got)
	}
}

func TestApplyIsIdempotent(t *testing.T) {
	first, err := Apply(sourceWithQoder, testOptions())
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	second, err := Apply(first.Source, testOptions())
	if err != nil {
		t.Fatalf("apply again: %v", err)
	}
	if first.Source != second.Source {
		t.Fatalf("the second apply changed the file:\n--- first ---\n%s\n--- second ---\n%s", first.Source, second.Source)
	}
}

func TestApplyReplacesAnOldProviderBlock(t *testing.T) {
	source := `providers:
  - name: gooddy
    type: openai
    api_base: http://127.0.0.1:4319/v1
  - name: other
    type: acp

models:
`
	result, err := Apply(source, testOptions())
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if strings.Contains(result.Source, "api_base: http://127.0.0.1:4319/v1") {
		t.Fatalf("the stale openai provider survived:\n%s", result.Source)
	}
	if !strings.Contains(result.Source, "  - name: other\n    type: acp") {
		t.Fatalf("the neighbouring provider was damaged:\n%s", result.Source)
	}
	if got := strings.Count(result.Source, "  - name: gooddy\n"); got != 1 {
		t.Fatalf("gooddy provider appears %d times", got)
	}
}

func TestWriteKeepsABackupAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(configPath, []byte(sourceWithQoder), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := Write(configPath, testOptions()); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := os.Stat(configPath + ".bak"); err != nil {
		t.Fatalf("no backup was kept: %v", err)
	}
	first, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(first), "  - name: gooddy") {
		t.Fatalf("the provider was not written:\n%s", first)
	}
	if _, err := Write(configPath, testOptions()); err != nil {
		t.Fatalf("write again: %v", err)
	}
	second, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read again: %v", err)
	}
	if string(first) != string(second) {
		t.Fatalf("the second write changed the file")
	}
}

func TestWriteCreatesAMissingConfig(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "nested", "config.yaml")
	if _, err := Write(configPath, testOptions()); err != nil {
		t.Fatalf("write: %v", err)
	}
	written, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(written), "  - name: gooddy") || !strings.Contains(string(written), "  - model: gooddy/google-ai-mode") {
		t.Fatalf("incomplete config:\n%s", written)
	}
}

// Coddy skips an ACP model in its compaction chain, so the button "Сжать
// сейчас" needs a summarizer behind another provider. Setup points it at the
// loopback endpoint of this binary.
func TestApplyRegistersTheSummarizerAsTheCompactionModel(t *testing.T) {
	result, err := Apply(sourceWithQoder, testOptions())
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	for _, want := range []string{
		"  - name: gooddy-local\n    type: openai\n    api_base: http://127.0.0.1:47654/v1\n    api_key: gooddy-local",
		"  - model: gooddy-local/gooddy-ai-mode\n    max_context_tokens: 128000",
		"compaction:\n  enable: true\n  model: gooddy-local/gooddy-ai-mode",
	} {
		if !strings.Contains(result.Source, want) {
			t.Fatalf("missing %q in:\n%s", want, result.Source)
		}
	}
	if !result.CompactionSet || result.CompactionModel != "gooddy-local/gooddy-ai-mode" {
		t.Fatalf("result = %+v", result)
	}
}

// The person's own compaction settings survive setup: only the model line is
// replaced, and nothing is added twice.
func TestApplyKeepsTheExistingCompactionSettings(t *testing.T) {
	source := sourceWithQoder + `
compaction:
  auto_enable: false
  threshold_percent: 80
  keep_recent_turns: 4
  model: ""
`
	result, err := Apply(source, testOptions())
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	for _, want := range []string{
		"  auto_enable: false",
		"  threshold_percent: 80",
		"  keep_recent_turns: 4",
		"  model: gooddy-local/gooddy-ai-mode",
	} {
		if got := strings.Count(result.Source, want); got != 1 {
			t.Fatalf("%q appears %d times in:\n%s", want, got, result.Source)
		}
	}
	if strings.Contains(result.Source, "  enable: true") {
		t.Fatalf("an existing compaction section must keep its own switches:\n%s", result.Source)
	}
	second, err := Apply(result.Source, testOptions())
	if err != nil {
		t.Fatalf("apply again: %v", err)
	}
	if second.Source != result.Source {
		t.Fatalf("the second apply changed the file:\n%s", second.Source)
	}
}
