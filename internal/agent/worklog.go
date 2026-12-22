package agent

import (
	"fmt"
	"strings"

	"gooddy-acp/internal/tools"
)

// workLogTitle opens the digest of the turn's tool calls. The block lives in the
// answer text because that is the only channel Coddy passes to the next model:
// the provider's tool calls are kept in the session as agent_tools and shown in
// the chat, but no model receives them (Coddy passes only its own tool rows).
// After a switch to another provider the next model therefore knows nothing of
// the work unless the answer says so.
const workLogTitle = "**gooddy-acp — что сделано инструментами провайдера** (вызовы агента Coddy другой модели не передаёт)"

// Caps keep the digest short: a turn may run dozens of calls, and the block ends
// up in the answer the person reads.
const (
	workLogWrites   = 12
	workLogCommands = 6
	workLogFailures = 4
)

// workLogText summarizes the tool calls of one turn: what was written, what was
// run and what failed. Reading calls are only counted — the text they returned
// is in the files already.
func workLogText(results []tools.CallResult) string {
	if len(results) == 0 {
		return ""
	}
	writes := make([]string, 0, 4)
	commands := make([]string, 0, 4)
	failures := make([]string, 0, 2)
	reads := make([]string, 0, 4)
	counts := map[string]int{}
	order := make([]string, 0, 4)
	for _, result := range results {
		switch {
		case result.IsError:
			failures = append(failures, fmt.Sprintf("`%s` — %s", result.Call.ID, clipLine(result.Text, 140)))
		case result.Call.ID == "write":
			writes = append(writes, writeDigest(result))
		case result.Call.ID == "run_command":
			commands = append(commands, commandDigest(result))
		default:
			if _, seen := counts[result.Call.ID]; !seen {
				order = append(order, result.Call.ID)
			}
			counts[result.Call.ID]++
		}
	}
	for _, id := range order {
		reads = append(reads, fmt.Sprintf("`%s` ×%d", id, counts[id]))
	}
	lines := make([]string, 0, 8)
	lines = append(lines, listLines(writes, workLogWrites)...)
	lines = append(lines, listLines(commands, workLogCommands)...)
	if len(reads) > 0 {
		lines = append(lines, "прочитано и найдено: "+strings.Join(reads, ", "))
	}
	lines = append(lines, listLines(failures, workLogFailures)...)
	if len(lines) == 0 {
		return ""
	}
	for index, line := range lines {
		switch {
		case strings.HasPrefix(line, "прочитано"):
		case strings.HasPrefix(line, "ошибки:") || strings.HasPrefix(line, "  "):
			if strings.HasPrefix(line, "  ") {
				lines[index] = "  " + strings.TrimSpace(line)
			}
		default:
			lines[index] = "- " + line
		}
	}
	return "\n\n---\n" + workLogTitle + "\n" + strings.Join(lines, "\n")
}

// listLines formats the entries of one kind, keeping the cap and naming what was
// dropped, so the count stays honest.
func listLines(entries []string, limit int) []string {
	if len(entries) == 0 {
		return nil
	}
	lines := make([]string, 0, limit+1)
	for index, entry := range entries {
		if index >= limit {
			lines = append(lines, fmt.Sprintf("  … ещё %d", len(entries)-index))
			break
		}
		lines = append(lines, entry)
	}
	return lines
}

// writeDigest names the file and its new size: that is what tells the next model
// which files the turn touched.
func writeDigest(result tools.CallResult) string {
	path := strings.TrimSpace(tools.StringArg(result.Call.Arguments, "path"))
	if path == "" {
		path = clipLine(result.Text, 80)
	}
	size := len([]byte(tools.RawStringArg(result.Call.Arguments, "content")))
	return fmt.Sprintf("`write` `%s` — %d байт", clipLine(path, 120), size)
}

// commandDigest keeps the exit code and a short form of the command: the next
// model needs to know that checks ran and whether they passed.
func commandDigest(result tools.CallResult) string {
	exit := ""
	for _, line := range strings.Split(result.Text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "exit_code:") {
			exit = " exit " + strings.TrimSpace(strings.TrimPrefix(trimmed, "exit_code:"))
			break
		}
	}
	command := clipLine(tools.StringArg(result.Call.Arguments, "command"), 90)
	if command == "" {
		return "`run_command`" + exit
	}
	return "`run_command`" + exit + ": `" + command + "`"
}

// clipLine takes the first line of a text, folds its whitespace and cuts it to
// the limit — a whole stack trace never belongs in the digest.
func clipLine(text string, limit int) string {
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		collapsed := strings.Join(strings.Fields(line), " ")
		if collapsed == "" {
			continue
		}
		runes := []rune(collapsed)
		if len(runes) > limit {
			return string(runes[:limit]) + "…"
		}
		return collapsed
	}
	return ""
}
