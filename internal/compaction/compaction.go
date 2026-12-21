// Package compaction turns a long dialogue into a summary plus the last few
// turns, so the request document stays small without losing what was agreed
// earlier in the session.
package compaction

import (
	"fmt"
	"strings"

	"gooddy-acp/internal/prompts"
)

// Settings controls when the history is compacted.
type Settings struct {
	Enabled         bool
	ThresholdTokens int
	KeepRecent      int
}

// Result is the history as it goes into the request document.
type Result struct {
	Summary   string
	History   []map[string]any
	Compacted bool
	Tokens    int
}

// Estimate measures a history the way the provider does: four characters per
// token is close enough for a threshold.
func Estimate(turns []map[string]any) int {
	characters := 0
	for _, turn := range turns {
		characters += len(fmt.Sprint(turn["user"])) + len(fmt.Sprint(turn["assistant"]))
	}
	return characters / 4
}

// Apply keeps the recent turns and folds the older ones into a summary built
// from the compaction templates, so the wording stays editable in the prompts
// config.
func Apply(turns []map[string]any, settings Settings, promptSet prompts.Set) Result {
	tokens := Estimate(turns)
	result := Result{History: turns, Tokens: tokens}
	if !settings.Enabled || settings.ThresholdTokens <= 0 || tokens < settings.ThresholdTokens {
		return result
	}
	keep := settings.KeepRecent
	if keep < 0 {
		keep = 0
	}
	if keep > len(turns) {
		keep = len(turns)
	}
	older := turns[:len(turns)-keep]
	result.History = append([]map[string]any{}, turns[len(turns)-keep:]...)
	result.Compacted = true
	result.Summary = summarize(older, promptSet)
	return result
}

// summarize renders the older turns into one block. The seed and the
// instruction come from the prompts config.
func summarize(turns []map[string]any, promptSet prompts.Set) string {
	lines := make([]string, 0, len(turns)*2)
	for _, turn := range turns {
		lines = append(lines, "user: "+digest(fmt.Sprint(turn["user"]), userDigestLimit))
		lines = append(lines, "assistant: "+digest(fmt.Sprint(turn["assistant"]), answerDigestLimit))
	}
	parts := make([]string, 0, 3)
	for _, template := range []string{"compactionSeed", "compactionInstruction"} {
		if text := strings.TrimSpace(promptSet.Text(template)); text != "" {
			parts = append(parts, text)
		}
	}
	parts = append(parts, strings.Join(lines, "\n"))
	return strings.TrimSpace(strings.Join(parts, "\n\n"))
}

// Digest limits for the folded turns. The old flat cut kept 400 characters of
// every message, so a decision taken at the end of an answer was lost and the
// model got a row of halves instead of an agreement.
const (
	userDigestLimit   = 800
	answerDigestLimit = 1600
)

// digest keeps the beginning and the end of a long text. A decision taken at the
// end of an answer matters as much as the question that started the turn.
func digest(value string, limit int) string {
	collapsed := strings.Join(strings.Fields(value), " ")
	if len(collapsed) <= limit {
		return collapsed
	}
	head := limit * 2 / 3
	tail := limit - head
	return collapsed[:head] + " … " + collapsed[len(collapsed)-tail:]
}

// Prompt is the instruction that turns the current AI Mode dialogue into a
// summary. The wording is Coddy's own compaction instruction, so a summary of
// this provider is compacted by the same rules as anywhere else in Coddy.
func Prompt(promptSet prompts.Set) string {
	return strings.Join([]string{
		strings.TrimSpace(promptSet.Text("compactionIntro")),
		"",
		"<coddy-compaction-instruction>",
		strings.TrimSpace(promptSet.Text("compactionInstruction")),
		"</coddy-compaction-instruction>",
	}, "\n")
}

// Handoff is what seeds the new dialogue: the summary, and the last turns kept
// verbatim so the continuation does not lose the working state.
func Handoff(summary string, turns []map[string]any, keepRecent int, promptSet prompts.Set) string {
	parts := []string{
		strings.TrimSpace(promptSet.Text("handoffIntro")),
		"",
		strings.TrimSpace(promptSet.Text("handoffContextTitle")),
		strings.TrimSpace(summary),
	}
	keep := keepRecent
	if keep < 0 {
		keep = 0
	}
	if keep > len(turns) {
		keep = len(turns)
	}
	if keep > 0 {
		parts = append(parts, "", strings.TrimSpace(promptSet.Text("handoffRecentTitle")))
		for _, turn := range turns[len(turns)-keep:] {
			parts = append(parts, "", "User:", fmt.Sprint(turn["user"]), "", "Assistant:", fmt.Sprint(turn["assistant"]))
		}
	}
	return strings.Join(parts, "\n")
}

func truncate(value string, limit int) string {
	value = strings.Join(strings.Fields(value), " ")
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "…"
}
