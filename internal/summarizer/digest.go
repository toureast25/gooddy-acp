// A local digest is the summarizer's guarantee to answer in time: Coddy cancels
// the whole compaction after about fifteen seconds and may ask for two summaries
// in a row, so when Google AI Mode is slow, refuses or is not available, the
// endpoint still returns a usable compaction of the transcript instead of an
// error. The digest follows Coddy's own compaction rules: the goal, the user's
// messages, decisions, file paths, commands and what is still left to do.
package summarizer

import (
	"regexp"
	"strings"
)

const (
	digestTitle    = "## Сжатая переписка (краткая выжимка)"
	digestLineMax  = 300
	digestTotalMax = 4000
	digestUserMax  = 12
	digestFactsMax = 30
)

var (
	digestPath    = regexp.MustCompile(`(?:[A-Za-z]:\\[^\s"']+|(?:\.{1,2}/|/)[\w./-]+\.\w+|\b[\w-]+\.(?:go|js|ts|py|md|json|yaml|yml|ps1|cmd|exe)\b)`)
	digestCommand = regexp.MustCompile("(?i)\\b(?:go build|go test|go vet|go fmt|npm [a-z]+|npx [a-z]+|git [a-z-]+|make\\b|coddy [a-z-]+|gooddy [a-z-]+)")
	digestTodo    = regexp.MustCompile(`(?i)\b(?:осталось|остал[оа]сь|нужно|надо|следующ|todo|дальше|не сделано|предстоит)`)
	digestDecided = regexp.MustCompile(`(?i)\b(?:решено|решили|выбрал|сделано|готово|исправлено|добавлено|удалено|проверено|работает|ошибка|причина)\b`)
)

// Digest is the local compaction of the messages: fast, deterministic and good
// enough to continue the work with the transcript attached in full.
func Digest(messages []Message) string {
	var users, facts, todos, paths, commands []string
	seen := map[string]bool{}
	for _, message := range messages {
		for _, line := range strings.Split(message.Content, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "```") {
				continue
			}
			role := strings.TrimSpace(message.Role)
			if role == "" || role == "user" {
				if !strings.HasPrefix(line, "#") {
					users = appendUnique(users, clip(line, digestLineMax), digestUserMax, seen)
				}
			}
			if digestTodo.MatchString(line) {
				todos = appendUnique(todos, clip(line, digestLineMax), digestFactsMax, seen)
				continue
			}
			if digestDecided.MatchString(line) {
				facts = appendUnique(facts, clip(line, digestLineMax), digestFactsMax, seen)
			}
			for _, match := range digestPath.FindAllString(line, 3) {
				paths = appendUnique(paths, match, digestFactsMax, seen)
			}
			for _, match := range digestCommand.FindAllString(line, 2) {
				commands = appendUnique(commands, match, digestFactsMax, seen)
			}
		}
	}
	parts := []string{digestTitle}
	if len(users) > 0 {
		parts = append(parts, "", "### Запросы пользователя", bullet(users))
	}
	if len(facts) > 0 {
		parts = append(parts, "", "### Решения и состояние", bullet(facts))
	}
	if len(todos) > 0 {
		parts = append(parts, "", "### Что осталось", bullet(todos))
	}
	if len(paths) > 0 {
		parts = append(parts, "", "### Файлы", bullet(paths))
	}
	if len(commands) > 0 {
		parts = append(parts, "", "### Команды", bullet(commands))
	}
	digest := strings.Join(parts, "\n")
	if len([]rune(digest)) > digestTotalMax {
		digest = string([]rune(digest)[:digestTotalMax]) + "\n…"
	}
	return digest
}

func appendUnique(items []string, value string, limit int, seen map[string]bool) []string {
	key := strings.ToLower(strings.TrimSpace(value))
	if key == "" || seen[key] || len(items) >= limit {
		return items
	}
	seen[key] = true
	return append(items, value)
}

func bullet(items []string) string {
	lines := make([]string, 0, len(items))
	for _, item := range items {
		lines = append(lines, "- "+item)
	}
	return strings.Join(lines, "\n")
}

func clip(value string, limit int) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit]) + "…"
}
