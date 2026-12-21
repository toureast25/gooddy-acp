package extract

import (
	"regexp"
	"strings"
)

// Google appends its own file-card UI to an answer ("- Ваш файл", a lone
// bullet, "Показать больше"). It is not part of the answer and must not reach
// the model. This port keeps the Node rule: only a block that ends the answer
// and is separated from it by a blank line is removed.
var (
	artifactLinePattern = regexp.MustCompile(`(?i)^\s*(?:[-*•·]\s*)?(?:ваш файл|your file|показать больше|show more|показать ещё)\s*$`)
	bulletOnlyPattern   = regexp.MustCompile(`^\s*[-*•·]\s*$`)
	// Google prints its own panel note under every code block. It is chrome of
	// the page, not part of the answer, and sitting between two halves of one
	// block it used to break a long listing in two.
	codeCaptionPattern = regexp.MustCompile(`(?i)^\s*(?:используйте код с осторожностью|use code with caution)\.?\s*$`)
)

func isArtifactLine(line string) bool {
	return artifactLinePattern.MatchString(line) || bulletOnlyPattern.MatchString(line)
}

// CleanAnswerText removes a trailing Google file card from an answer, drops the
// code panel caption and joins the halves of a code block the caption split.
func CleanAnswerText(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
	lines = mergeSplitCodeBlocks(stripCodeCaptions(lines))
	// A code block may print "Показать больше" or "Ваш файл" as code, so only
	// lines outside a fence can be the card.
	fenced := fenceMask(lines)
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	start := end
	for start > 0 && ((!fenced[start-1] && isArtifactLine(lines[start-1])) || strings.TrimSpace(lines[start-1]) == "") {
		start--
	}
	trailing := lines[start:end]
	hasArtifact := false
	for offset, line := range trailing {
		if !fenced[start+offset] && isArtifactLine(line) {
			hasArtifact = true
			break
		}
	}
	if hasArtifact {
		// start is the first line of the trailing block: a blank line when the
		// block is separated from the answer, the artifact itself when it is
		// glued to the last paragraph. Only the separated form is the card.
		separated := start == 0 || strings.TrimSpace(lines[start]) == ""
		if separated {
			cut := start
			for cut > 0 && strings.TrimSpace(lines[cut-1]) == "" {
				cut--
			}
			lines = lines[:cut]
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// stripCodeCaptions drops Google's code panel note from the answer. Only lines
// outside a fence can be the caption: the same words may be part of a listing.
// One of the two blank lines around the caption goes with it, so the answer
// does not end up with a hole of three newlines where the note stood.
func stripCodeCaptions(lines []string) []string {
	fenced := fenceMask(lines)
	kept := make([]string, 0, len(lines))
	skipBlank := false
	for index, line := range lines {
		if !fenced[index] && codeCaptionPattern.MatchString(line) {
			skipBlank = len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == ""
			continue
		}
		if skipBlank {
			skipBlank = false
			if strings.TrimSpace(line) == "" {
				continue
			}
		}
		kept = append(kept, line)
	}
	return kept
}

// mergeSplitCodeBlocks joins two fences that Google broke apart with its own
// caption: with the caption gone the code around it is one block, and two fences
// with nothing between them read as two unrelated listings. Blocks are joined
// only when they carry the same language and nothing but blank lines separate
// them.
func mergeSplitCodeBlocks(lines []string) []string {
	out := make([]string, 0, len(lines))
	open := ""
	language := ""
	closedAt := -1
	for _, line := range lines {
		marker := fenceMarker(line)
		if open != "" {
			out = append(out, line)
			if marker == open && closesFenceLine(line, open) {
				open = ""
				closedAt = len(out) - 1
			}
			continue
		}
		if marker != "" {
			next := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), marker))
			if closedAt >= 0 && next == language {
				// Drop the closing fence of the previous block, the blank lines
				// and this opening fence: the code continues in one block.
				out = out[:closedAt]
				for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
					out = out[:len(out)-1]
				}
				open = marker
				continue
			}
			open = marker
			language = next
			closedAt = -1
			out = append(out, line)
			continue
		}
		if closedAt >= 0 && strings.TrimSpace(line) != "" {
			closedAt = -1
		}
		out = append(out, line)
	}
	return out
}

// closesFenceLine reports whether a line closes the fence opened with marker:
// at least the same number of markers and nothing after them.
func closesFenceLine(line, marker string) bool {
	text := strings.TrimLeft(line, " ")
	if len(line)-len(text) > 3 || !strings.HasPrefix(text, marker) {
		return false
	}
	return strings.TrimSpace(text[len(marker):]) == ""
}
