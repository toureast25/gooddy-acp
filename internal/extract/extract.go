package extract

import "strings"

// Result is what the provider needs from one page: which strategy recognised
// the answer, the heading it matched, the answer text and whether Google marked
// the block as complete.
type Result struct {
	Strategy string // primary | semantic | none
	Heading  string
	Answer   string
	Complete bool
}

// Answer reads the answer from a parsed page, trying the same strategies in the
// same order as the Node provider: the structured block first, then any heading
// that looks like a response heading, and nothing at all if the page is still
// thinking.
func Answer(page *Node, selectors Selectors) Result {
	if headings := matchingHeadings(FindAll(page, selectors.PrimaryHeading), selectors.HeadingPattern); len(headings) > 0 {
		heading := headings[len(headings)-1]
		return Result{
			Strategy: "primary",
			Heading:  squashed(heading.TextContent()),
			Answer:   containerText(heading, selectors),
			Complete: heading.Attrs[strings.ToLower(selectors.CompleteAttribute)] == selectors.CompleteValue,
		}
	}
	var semantic []*Node
	for _, selector := range selectors.SemanticHeadings {
		semantic = append(semantic, FindAll(page, selector)...)
	}
	if headings := matchingHeadings(dedupe(semantic), selectors.HeadingPattern); len(headings) > 0 {
		heading := headings[len(headings)-1]
		answer := ""
		if heading.Parent != nil {
			answer = strings.TrimSpace(heading.Parent.TextContent())
		}
		return Result{Strategy: "semantic", Heading: squashed(heading.TextContent()), Answer: answer}
	}
	return Result{Strategy: "none"}
}

func containerText(heading *Node, selectors Selectors) string {
	if heading.Parent == nil {
		return ""
	}
	parts := []string{}
	for _, node := range FindAll(heading.Parent, selectors.PrimaryContainer) {
		if text := strings.TrimSpace(node.TextContent()); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

// LatestResponse is the text fallback: the last answer heading and everything
// under it up to the last footer, exactly like extractLatestResponse on the
// Node side. A file card or "Попробовать без персонализации" can appear in the
// middle of an answer, so the last footer ends it and earlier footer lines are
// skipped as UI chrome. Lines inside a fenced code block are never a heading,
// a footer or UI chrome: a code block may contain those words, and cutting at
// one of them would drop the rest of the code.
func LatestResponse(pageText string, selectors Selectors) string {
	lines := strings.Split(strings.ReplaceAll(pageText, "\r", ""), "\n")
	fenced := fenceMask(lines)
	start := -1
	for index, line := range lines {
		if fenced[index] {
			continue
		}
		if selectors.HeadingPattern.MatchString(headingLine(line)) {
			start = index
		}
	}
	if start < 0 {
		return ""
	}
	end := len(lines)
	footer := -1
	for index := start + 1; index < len(lines); index++ {
		if fenced[index] {
			continue
		}
		if selectors.FooterPattern.MatchString(headingLine(lines[index])) {
			footer = index
		}
	}
	if footer >= 0 {
		end = footer
	}
	kept := make([]string, 0, end-start)
	for index := start + 1; index < end; index++ {
		if !fenced[index] && selectors.FooterPattern.MatchString(headingLine(lines[index])) {
			continue
		}
		kept = append(kept, lines[index])
	}
	result := strings.TrimSpace(strings.Join(kept, "\n"))
	if strings.Contains(result, "You are running inside gooddy-acp.") ||
		strings.Contains(result, "Available tools:") ||
		strings.HasPrefix(result, `[{"tool":`) {
		return ""
	}
	return result
}

func headingLine(line string) string {
	text := strings.TrimSpace(line)
	hashes := 0
	for hashes < len(text) && hashes < 6 && text[hashes] == '#' {
		hashes++
	}
	if hashes > 0 && hashes < len(text) && (text[hashes] == ' ' || text[hashes] == '\t') {
		return strings.TrimSpace(text[hashes:])
	}
	return text
}

// Blocked reports whether the page is a captcha or an unusual-traffic warning.
func Blocked(pageText string, selectors Selectors) bool {
	return selectors.BlockedPattern.MatchString(pageText)
}

// Refusal reports whether the answer is Google declining this particular query,
// and returns the phrase it used. A refusal is not a provider failure: the turn
// completed, Google simply would not answer what was asked.
func Refusal(answerText string, selectors Selectors) (string, bool) {
	lowered := strings.ToLower(answerText)
	for _, phrase := range refusalTexts {
		if strings.Contains(lowered, phrase) {
			return phrase, true
		}
	}
	return "", false
}

// Complete reports whether the answer block is finished, by the footer Google
// appends to a ready answer. It searches only after the last response heading
// so that a finished footer from a previous turn in the same thread does not
// falsely mark the current answer as complete.
func Complete(pageText string, selectors Selectors) bool {
	lines := strings.Split(strings.ReplaceAll(pageText, "\r", ""), "\n")
	lastHeading := -1
	for i, line := range lines {
		if selectors.HeadingPattern.MatchString(headingLine(line)) {
			lastHeading = i
		}
	}
	if lastHeading >= 0 {
		textAfter := strings.Join(lines[lastHeading:], "\n")
		return selectors.FinalPattern.MatchString(textAfter)
	}
	return selectors.FinalPattern.MatchString(pageText)
}

func matchingHeadings(nodes []*Node, pattern interface{ MatchString(string) bool }) []*Node {
	matched := make([]*Node, 0, len(nodes))
	for _, node := range nodes {
		if pattern.MatchString(squashed(node.TextContent())) {
			matched = append(matched, node)
		}
	}
	return matched
}

func dedupe(nodes []*Node) []*Node {
	seen := make(map[*Node]bool, len(nodes))
	unique := make([]*Node, 0, len(nodes))
	for _, node := range nodes {
		if !seen[node] {
			seen[node] = true
			unique = append(unique, node)
		}
	}
	return unique
}

func squashed(value string) string {
	return strings.Join(strings.Fields(value), " ")
}
