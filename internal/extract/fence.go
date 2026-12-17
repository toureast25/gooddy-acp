package extract

import "strings"

// fenceMarker returns the marker of a Markdown code fence opening or closing a
// line, or "" for an ordinary line. Only the two markers a serialized answer can
// contain are recognised: the provider writes three backticks itself, and a
// quoted answer may keep the tilde form.
func fenceMarker(line string) string {
	text := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(text, "```"):
		return "```"
	case strings.HasPrefix(text, "~~~"):
		return "~~~"
	}
	return ""
}

// fenceMask marks every line that belongs to a fenced code block, the fences
// themselves included. Google writes answer chrome ("Показать больше", "Ваш
// файл") as plain lines, and a code block may contain exactly those words, so
// the footer rules must not look inside a fence.
func fenceMask(lines []string) []bool {
	mask := make([]bool, len(lines))
	open := ""
	for index, line := range lines {
		marker := fenceMarker(line)
		if open == "" {
			if marker != "" {
				open = marker
				mask[index] = true
			}
			continue
		}
		mask[index] = true
		if marker == open {
			open = ""
		}
	}
	return mask
}
