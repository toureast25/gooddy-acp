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
)

func isArtifactLine(line string) bool {
	return artifactLinePattern.MatchString(line) || bulletOnlyPattern.MatchString(line)
}

// CleanAnswerText removes a trailing Google file card from an answer.
func CleanAnswerText(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r", ""), "\n")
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
