package compaction

import (
	"strings"
	"testing"

	"gooddy-acp/internal/prompts"
)

func turns(count int, size int) []map[string]any {
	history := make([]map[string]any, 0, count)
	body := strings.Repeat("x", size)
	for index := 0; index < count; index++ {
		history = append(history, map[string]any{
			"user":      "вопрос " + body,
			"assistant": "ответ " + body,
		})
	}
	return history
}

func TestShortHistoryIsNotCompacted(t *testing.T) {
	history := turns(2, 40)
	result := Apply(history, Settings{Enabled: true, ThresholdTokens: 100000, KeepRecent: 2}, prompts.Default())
	if result.Compacted {
		t.Fatal("a short history must not be compacted")
	}
	if result.Summary != "" {
		t.Fatalf("summary = %q", result.Summary)
	}
	if len(result.History) != len(history) {
		t.Fatalf("history length = %d", len(result.History))
	}
}

func TestLongHistoryIsFoldedIntoASummary(t *testing.T) {
	history := turns(5, 4000) // about 10k tokens
	result := Apply(history, Settings{Enabled: true, ThresholdTokens: 1000, KeepRecent: 2}, prompts.Default())
	if !result.Compacted {
		t.Fatal("a long history must be compacted")
	}
	if len(result.History) != 2 {
		t.Fatalf("history length = %d, want 2", len(result.History))
	}
	if !strings.Contains(result.Summary, "вопрос") || !strings.Contains(result.Summary, "ответ") {
		t.Fatalf("summary = %q", result.Summary)
	}
	for _, template := range []string{"compactionSeed", "compactionInstruction"} {
		text := strings.TrimSpace(prompts.Default().Text(template))
		if text != "" && !strings.Contains(result.Summary, text[:20]) {
			t.Fatalf("the summary does not use the %s template", template)
		}
	}
}

func TestDisabledCompactionKeepsEverything(t *testing.T) {
	history := turns(5, 4000)
	result := Apply(history, Settings{Enabled: false, ThresholdTokens: 1, KeepRecent: 1}, prompts.Default())
	if result.Compacted || len(result.History) != len(history) {
		t.Fatalf("history length = %d, compacted = %t", len(result.History), result.Compacted)
	}
}

func TestEstimateCountsCharactersOfBothSides(t *testing.T) {
	history := []map[string]any{{"user": strings.Repeat("a", 400), "assistant": strings.Repeat("a", 400)}}
	if tokens := Estimate(history); tokens != 200 {
		t.Fatalf("tokens = %d, want 200", tokens)
	}
}
