package extract

import "regexp"

// Selectors mirrors the defaults of src/google-selectors.js. Google changes the
// page from time to time, so these strings stay data: the fixture test in this
// package fails when they stop matching the real markup, exactly like the
// JavaScript contract test does.
type Selectors struct {
	PrimaryHeading    string
	PrimaryContainer  string
	CompleteAttribute string
	CompleteValue     string
	SemanticHeadings  []string
	HeadingPattern    *regexp.Regexp
	FooterPattern     *regexp.Regexp
	FinalPattern      *regexp.Regexp
	BlockedPattern    *regexp.Regexp
}

var (
	responseHeadings = []string{"Ответ в режиме ИИ", "Ответ ИИ", "AI Mode response", "AI response"}
	footerTexts      = []string{
		"ИИ может ошибаться", "Перейти к предыдущему запросу", "Ответ от режима ИИ готов",
		"Попробовать без персонализации", "Ваш файл", "Доступно только вам",
		"AI can make mistakes", "Go to previous query", "AI Mode response is ready",
		"Try without personalization", "Your file", "Only you can see this",
	}
	finalTexts   = []string{"Ответ от режима ИИ готов", "AI Mode response is ready"}
	blockedTexts = []string{
		"unusual traffic", "система обнаружила необычный трафик", "captcha",
		"подтвердите, что вы не робот",
	}
	// Google declines an individual query when it looks unanswerable on its own,
	// usually a short question without a subject ("про что он?"). This is not a
	// bot check: the same page answers a self-contained question normally.
	refusalTexts = []string{
		"не удается дать ответ", "не удаётся дать ответ", "не могу дать ответ",
		"попробуйте спросить что-нибудь другое",
		"can't answer this search", "cannot answer this search",
		"try asking something else", "i can't help with that", "i cannot help with that",
	}
)

// DefaultSelectors returns the same selectors and locale patterns the Node
// provider uses, so both implementations read one page the same way.
func DefaultSelectors() Selectors {
	return Selectors{
		PrimaryHeading:    `h3[data-ignore-copy]`,
		PrimaryContainer:  `[data-subtree="aimfl"]`,
		CompleteAttribute: "data-complete",
		CompleteValue:     "true",
		SemanticHeadings:  []string{`[role="heading"]`, "h2", "h3"},
		HeadingPattern:    anchored(responseHeadings),
		FooterPattern:     anchored(footerTexts),
		FinalPattern:      alternation(finalTexts),
		BlockedPattern:    alternation(blockedTexts),
	}
}

// anchored builds the `^(?:a|b|c).*$` pattern the Node side compiles for
// headings and footers.
func anchored(values []string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)^(?:` + alternationSource(values) + `).*$`)
}

func alternation(values []string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:` + alternationSource(values) + `)`)
}

func alternationSource(values []string) string {
	source := ""
	for index, value := range values {
		if index > 0 {
			source += "|"
		}
		source += regexp.QuoteMeta(value)
	}
	return source
}
